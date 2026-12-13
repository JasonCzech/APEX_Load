import EntraGrantEditor from './EntraGrantEditor'
import EntraDirectorySearch from './EntraDirectorySearch'
import DirectoryMappingsWorkspace from './DirectoryMappingsWorkspace'
import './Access.css'
import { settingsHref } from './settingsNavigation'
import { useAccessWorkspace } from './useAccessWorkspace'
import AccessNavigation, { type AccessNavigationCounts } from './AccessNavigation'
import { csvBlob, reviewPriority } from './accessReporting'
import AccessUsagePanel from './AccessUsagePanel'
import EmptyState from './ux/EmptyState'
import FormField from './ux/FormField'
import LoadingState from './ux/LoadingState'
import ReturnBanner from './ux/ReturnBanner'
import TabList from './ux/TabList'
import { confirmAction } from './ux/confirmAction'
import { useInfiniteScrollTrigger } from './ux/useInfiniteScrollTrigger'
import { handleTabKey } from './tabKeyboard'
import AuditTrailWorkspace from './AuditTrailWorkspace'
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import type { Dispatch, SetStateAction } from 'react'
import { useApi } from '../hooks/useApi'
import {
  DashboardAccessReviewResponse,
  DashboardAuditEvent,
  DashboardServiceAccount,
  DashboardSystemSettings,
  DashboardUser,
  DashboardUserRoleBinding,
  DashboardUserRoleScopeType,
  UsageAccountingBucket,
} from '../types'
import { readStoredString, writeStoredString } from '../utils/browserStorage'
import { downloadBlob } from '../utils/fileUtils'
import { getErrorMessage } from '../utils/errorUtils'
import { useHasTopbarContributionProvider, useTopbarContribution } from '../hooks/TopbarContributionProvider'
import { useNavigationGuard, useNavigationGuardRunner, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import { AccessIssuedKeyModal } from './AccessIssuedKeyModal'
import { SortHeader } from './SortHeader'
import { type ConfiguredSettingEntry } from './accessConfiguredSummaryModel'
import { isAccessWorkspaceView, resolveAccessFieldFromEventTarget } from './accessHelpCatalog'
import AccessRightRail, { ACCESS_RIGHT_RAIL_COLLAPSED_KEY } from './AccessRightRail'
import AuditEventDetailsCard from './AuditEventDetailsCard'
import { type SelectedSettingTarget } from './settingsHelpCatalog'
import { normalizeDashboardSystemSettings } from './settingsPageModel'
import { useSettingFieldSelection } from './useSettingFieldSelection'
import type {
  UserSortField, AccountSortField,
  SortState, AccessPageProps, PurposePreset, ServiceAccountForm,
  UserForm, UserBindingForm, UserFilterState, AccountFilterState, AuditTrailFilterForm, IssuedKeyState,
} from './accessTypes'
import {
  PURPOSE_PRESETS, GLOBAL_ROLE_OPTIONS, SCOPED_ROLE_OPTIONS, SCOPE_OPTIONS, ROLE_LABELS, SCOPE_LABELS,
  userSortDefaults, accountSortDefaults, preferredTab, normalizePermittedAccessView, presetByID,
  buildPresetForm, formFromServiceAccount, emptyAuditTrailFilter, toggleValue, toProjectRolesPayload,
  mergeScopedRolesPayload, parseOptionalDateTime, rotationDaysError, rotationDaysValue, timestampValue, formatTimestamp,
  formatRoleList, roleOptionsForScope, uniqueValues, includesQuery, comparePrimitive,
  stableSort, nextSort, defaultScopeID, createUserBindingDraft, initialUserBindingDrafts,
  userBindingDraftFromBinding, bindingSignature, draftSignature, isValidUserBindingDraft, normalizedUserBindingDrafts, userStatusBadge,
  accountBadges, accountStatusKeys, bindingLabel, directoryBindingSource, userRoleList, userAccessLabels, userMatchesDomain,
  userMatchesProject, accountRoleList, accountAccessLabels, accountMatchesDomain, accountMatchesProject,
  usageSummary, usageForUser,
} from './accessUtils'

const USER_BATCH_SIZE = 50

type AuthoritativeEntity<T> = {
  entity: T
  listScope?: string | null
  isSatisfiedBy?: (serverEntity: T, authoritativeEntity: T) => boolean
}

function canonicalize(value: unknown): unknown {
  if (Array.isArray(value)) {
    return value
      .map(canonicalize)
      .sort((left, right) => JSON.stringify(left).localeCompare(JSON.stringify(right)))
  }
  if (value && typeof value === 'object') {
    return Object.keys(value as Record<string, unknown>)
      .sort()
      .reduce<Record<string, unknown>>((result, key) => {
        result[key] = canonicalize((value as Record<string, unknown>)[key])
        return result
      }, {})
  }
  return value
}

function dataSignature(value: unknown): string {
  return JSON.stringify(canonicalize(value))
}

function serverHasAuthoritativeEntity<T>(serverEntity: T, authoritative: AuthoritativeEntity<T>): boolean {
  const authoritativeEntity = authoritative.entity
  if (dataSignature(serverEntity) === dataSignature(authoritativeEntity)) return true
  return authoritative.isSatisfiedBy?.(serverEntity, authoritativeEntity) || false
}

function reconcileAuthoritativeEntities<T extends { id: string; updated_at: string }>(
  serverEntities: T[],
  authoritativeEntities: Map<string, AuthoritativeEntity<T>>,
  deletedEntityIDs: Set<string>,
  listScope?: string,
): { entities: T[]; deletedFromResponse: number; insertedAuthoritative: number } {
  const seen = new Set<string>()
  let deletedFromResponse = 0
  const entities = serverEntities.flatMap(serverEntity => {
    if (deletedEntityIDs.has(serverEntity.id)) {
      deletedFromResponse += 1
      return []
    }
    seen.add(serverEntity.id)
    const authoritative = authoritativeEntities.get(serverEntity.id)
    if (!authoritative) return [serverEntity]
    if (serverHasAuthoritativeEntity(serverEntity, authoritative)) {
      authoritativeEntities.delete(serverEntity.id)
      return [serverEntity]
    }
    return [authoritative.entity]
  })

  let insertedAuthoritative = 0
  authoritativeEntities.forEach(authoritative => {
    if (deletedEntityIDs.has(authoritative.entity.id) || seen.has(authoritative.entity.id)) return
    if (authoritative.listScope === null) return
    if (authoritative.listScope !== undefined && authoritative.listScope !== listScope) return
    entities.unshift(authoritative.entity)
    seen.add(authoritative.entity.id)
    insertedAuthoritative += 1
  })

  return { entities, deletedFromResponse, insertedAuthoritative }
}

const ONBOARD_DRAFT_GUARD_ID = 'access-onboard-user-draft'
const ACCOUNT_CREATION_DRAFT_GUARD_ID = 'access-service-account-create-draft'
const UNCOPIED_ISSUED_KEY_GUARD_ID = 'access-uncopied-issued-key'

function userDraftSignature(form: UserForm, bindings: UserBindingForm[]): string {
  return dataSignature({
    form,
    bindings: normalizedUserBindingDrafts(bindings).map(draftSignature),
  })
}

function serviceAccountDraftSignature(form: ServiceAccountForm): string {
  return dataSignature(form)
}

function userMutationStateSignature(user: DashboardUser): string {
  return dataSignature({
    subject: user.subject,
    email: user.email || '',
    displayName: user.display_name || '',
    active: user.active,
    bindings: (user.bindings || []).map(binding => bindingSignature(binding)),
  })
}

function accountMutationStateSignature(account: DashboardServiceAccount): string {
  return dataSignature({
    name: account.name,
    description: account.description || '',
    ownerID: account.owner_id || '',
    contactEmail: account.contact_email || '',
    active: account.active,
    globalRoles: account.global_roles || [],
    projectRoles: account.project_roles || {},
    domainRoles: account.domain_roles || {},
    applicationRepositoryRoles: account.application_repository_roles || {},
    scopes: account.scopes || [],
    expiresAt: account.expires_at || '',
    keyRotatedAt: account.key_rotated_at || '',
    rotationIntervalDays: account.rotation_interval_days || 0,
    rotationDueAt: account.rotation_due_at || '',
  })
}

function isValidOptionalEmail(value: string): boolean {
  const trimmed = value.trim()
  if (!trimmed) return true
  return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(trimmed)
}

async function confirmBroadAutomationScope(scopes: string[], subject: string): Promise<boolean> {
  if (!scopes.includes('automation:*')) return true
  if (typeof window === 'undefined') return true
  return (await confirmAction(`${subject} includes automation:*, which allows any service-account token scope after RBAC also permits the route. Continue?`, { title: 'Grant broad automation scope', confirmLabel: 'Grant scope' }))
}

function additionalScopedRoleEntries(
  account: DashboardServiceAccount,
  projects: { id: string; name: string }[],
  domains: { id: string; name: string }[],
  applicationRepository?: { id: string; name: string } | null,
): Array<{ key: string; label: string; roles: string[] }> {
  const entries: Array<{ key: string; label: string; roles: string[] }> = []
  const collect = (scopeLabel: string, rolesByID: Record<string, string[]> | undefined, labelForID: (id: string) => string) => {
    Object.entries(rolesByID || {}).forEach(([id, roles]) => {
      const additionalRoles = (roles || []).slice(1)
      if (additionalRoles.length > 0) {
        entries.push({ key: `${scopeLabel}:${id}`, label: `${scopeLabel}: ${labelForID(id)}`, roles: additionalRoles })
      }
    })
  }
  collect('Domain', account.domain_roles, id => domains.find(domain => domain.id === id)?.name || id)
  collect('Project', account.project_roles, id => projects.find(project => project.id === id)?.name || id)
  collect('Repository', account.application_repository_roles, id => (applicationRepository?.id === id ? applicationRepository.name : id))
  return entries
}

/** Advance an editor session generation and cancel any tracked in-flight save. */
function invalidateEditSession(
  sessionGenRef: { current: number },
  inFlightRef: { current: { cancelledByDiscard: boolean } | null },
) {
  sessionGenRef.current += 1
  if (inFlightRef.current) {
    inFlightRef.current.cancelledByDiscard = true
    inFlightRef.current = null
  }
}

const EMPTY_USER_FORM: UserForm = { subject: '', email: '', displayName: '' }

function userEditProfile(user: DashboardUser): UserForm {
  return { subject: user.subject || '', email: user.email || '', displayName: user.display_name || '' }
}

const initialBindingScopeTier = (
  projects: { length: number },
  domains: { length: number },
  activeProject?: unknown,
  activeDomain?: unknown,
  applicationRepository?: unknown,
) => {
  if (activeProject || projects.length > 0) return 3
  if (activeDomain || domains.length > 0) return 2
  if (applicationRepository) return 1
  return 0
}

export default function AccessPage({
  accessView,
  onViewChange,
  onDestinationChange,
  authMode,
  authStatus,
  projects,
  domains = [],
  applicationRepository,
  activeDomain,
  activeProject,
  canManageUserLifecycle: rawCanManageUserLifecycle,
  canManageUserBindings: rawCanManageUserBindings,
  canViewUserActivity: rawCanViewUserActivity,
  canManageServiceAccounts: rawCanManageServiceAccounts,
  canManageSystem: rawCanManageSystem = true,
  canAccessSecurityPolicies: rawCanAccessSecurityPolicies,
  canViewAudit: rawCanViewAudit = false,
  canManageProjects: rawCanManageProjects = false,
  effectiveAccessLoading = false,
  returnTo,
  currentHash,
  summaryCounts,
  onCountsChange,
  accessReviewRefreshSignal = 0,
}: AccessPageProps) {
  const canManageUserLifecycle = !effectiveAccessLoading && rawCanManageUserLifecycle
  const canManageUserBindings = (!effectiveAccessLoading || authStatus?.provider === 'entra') && rawCanManageUserBindings
  const canViewUserActivity = !effectiveAccessLoading && rawCanViewUserActivity
  const canManageServiceAccounts = !effectiveAccessLoading && rawCanManageServiceAccounts
  const canManageSystem = !effectiveAccessLoading && rawCanManageSystem
  const canAccessSecurityPolicies = rawCanAccessSecurityPolicies === undefined
    ? undefined
    : (!effectiveAccessLoading && rawCanAccessSecurityPolicies)
  const canViewAudit = !effectiveAccessLoading && rawCanViewAudit
  const canManageProjects = !effectiveAccessLoading && rawCanManageProjects
  const api = useApi()
  const resolvedAuthMode = authMode ?? authStatus?.mode
  const onDestinationChangeRef = useRef(onDestinationChange)
  onDestinationChangeRef.current = onDestinationChange
  const settingsHrefForAuth = settingsHref('authentication', currentHash)
  const { runGuarded: runNavigationGuarded, markClean: markGuardClean, isPromptOpen, afterPromptClose } = useNavigationGuardRunner()
  const runGuarded = useCallback(
    (proceed: () => void) => runNavigationGuarded(proceed, [UNCOPIED_ISSUED_KEY_GUARD_ID]),
    [runNavigationGuarded],
  )
  const canUseUsers = canManageUserLifecycle || canManageUserBindings
  const entra = authStatus?.provider === 'entra'
  const canManageDirectory = entra && canUseUsers
  const { view: currentAccessView, setView: setAccessView, activeTab, userSubTab, serviceAccountSubTab, activitySubTab, setUserSubTab, setServiceAccountSubTab, setActivitySubTab } = useAccessWorkspace(preferredTab(canUseUsers, canManageServiceAccounts, canViewUserActivity), accessView, onViewChange)
  const [legacyLink, setLegacyLink] = useState({ userID: '', objectID: '' })
  const [accounts, setAccounts] = useState<DashboardServiceAccount[]>([])
  const [users, setUsers] = useState<DashboardUser[]>([])
  const [usersTotal, setUsersTotal] = useState(0)
  // The section list shows how many users exist, not how many match the
  // current filters, so it keeps the last unfiltered total.
  const [allUsersTotal, setAllUsersTotal] = useState<number | undefined>(undefined)
  const [usersLoadingMore, setUsersLoadingMore] = useState(false)
  const [usersExhausted, setUsersExhausted] = useState(false)
  const usersLoadingMoreRef = useRef(false)
  const [selectedUserID, setSelectedUserID] = useState('')
  const [selectedAccountID, setSelectedAccountID] = useState('')
  const [selectedActivity, setSelectedActivity] = useState<DashboardAuditEvent | null>(null)
  const [accountsLoaded, setAccountsLoaded] = useState(false)
  const [rightRailCollapsed, setRightRailCollapsed] = useState(
    () => readStoredString(ACCESS_RIGHT_RAIL_COLLAPSED_KEY) === 'true',
  )
  const [detailsFocusTrigger, setDetailsFocusTrigger] = useState(0)
  const [selectedFieldTarget, setSelectedFieldTarget] = useState<SelectedSettingTarget | null>(null)
  const pendingJumpFieldTargetRef = useRef<SelectedSettingTarget | null>(null)
  const [usageWindowLabel, setUsageWindowLabel] = useState('All recorded activity')
  const [systemSettings, setSystemSettings] = useState<DashboardSystemSettings | undefined>(undefined)
  const [savedSystemSettings, setSavedSystemSettings] = useState<DashboardSystemSettings | undefined>(undefined)
  const [systemSettingsLoading, setSystemSettingsLoading] = useState(false)
  const [systemSettingsLoadFailed, setSystemSettingsLoadFailed] = useState(false)
  const systemSettingsGenerationRef = useRef(0)
  const userInspectorHeadingRef = useRef<HTMLHeadingElement>(null)
  const [userInspectorFocusRequest, setUserInspectorFocusRequest] = useState(0)
  const userEditorHeadingRef = useRef<HTMLHeadingElement>(null)
  const [userEditorFocusRequest, setUserEditorFocusRequest] = useState(0)
  const editingAccountIDRef = useRef('')
  const accountEditorHeadingRef = useRef<HTMLHeadingElement>(null)
  const [accountEditorFocusRequest, setAccountEditorFocusRequest] = useState(0)
  useEffect(() => {
    if (userInspectorFocusRequest && !rightRailCollapsed) {
      userInspectorHeadingRef.current?.focus({ preventScroll: true })
      userInspectorHeadingRef.current?.scrollIntoView?.({ block: 'nearest' })
    }
  }, [userInspectorFocusRequest, rightRailCollapsed])

  const openRightRailDetails = useCallback(() => {
    setRightRailCollapsed(previous => {
      if (previous) {
        writeStoredString(ACCESS_RIGHT_RAIL_COLLAPSED_KEY, 'false')
      }
      return false
    })
    setDetailsFocusTrigger(value => value + 1)
  }, [])

  const toggleRightRailCollapsed = useCallback(() => {
    setRightRailCollapsed(previous => {
      const next = !previous
      writeStoredString(ACCESS_RIGHT_RAIL_COLLAPSED_KEY, String(next))
      return next
    })
  }, [])

  const handleSelectFieldTarget = useCallback((resolved: SelectedSettingTarget) => {
    setSelectedFieldTarget(prev => (
      prev?.key === resolved.key && prev?.rowIndex === resolved.rowIndex ? prev : resolved
    ))
  }, [])

  const { callbackRef: accessMainCallbackRef, elementRef: accessMainRef } = useSettingFieldSelection(
    handleSelectFieldTarget,
    '',
    resolveAccessFieldFromEventTarget,
  )

  useEffect(() => {
    if (pendingJumpFieldTargetRef.current) {
      setSelectedFieldTarget(pendingJumpFieldTargetRef.current)
      pendingJumpFieldTargetRef.current = null
      return
    }
    setSelectedFieldTarget(null)
  }, [currentAccessView])

  useEffect(() => {
    const generation = ++systemSettingsGenerationRef.current
    if (!canManageSystem || typeof api.getSystemSettings !== 'function') {
      setSystemSettings(undefined)
      setSavedSystemSettings(undefined)
      setSystemSettingsLoading(false)
      setSystemSettingsLoadFailed(false)
      return
    }
    setSystemSettingsLoading(true)
    setSystemSettingsLoadFailed(false)
    void api.getSystemSettings()
      .then(response => {
        if (systemSettingsGenerationRef.current !== generation) return
        const normalized = normalizeDashboardSystemSettings(response)
        setSystemSettings(normalized)
        setSavedSystemSettings(normalized)
      })
      .catch(() => {
        if (systemSettingsGenerationRef.current !== generation) return
        setSystemSettings(undefined)
        setSavedSystemSettings(undefined)
        setSystemSettingsLoadFailed(true)
      })
      .finally(() => {
        if (systemSettingsGenerationRef.current === generation) {
          setSystemSettingsLoading(false)
        }
      })
    return () => {
      systemSettingsGenerationRef.current += 1
    }
  }, [api, canManageSystem])
  const [userFilters, setUserFilters] = useState<UserFilterState>({ query: '', status: '', role: '', domainID: '', projectID: '' })
  const [accountFilters, setAccountFilters] = useState<AccountFilterState>({ query: '', status: '', role: '', scope: '', domainID: '', projectID: '' })
  const [showUserMetadata, setShowUserMetadata] = useState(false)
  const [showAccountMetadata, setShowAccountMetadata] = useState(false)

  const [userSort, setUserSort] = useState<SortState<UserSortField>>({ field: 'user', direction: 'asc' })
  const [accountSort, setAccountSort] = useState<SortState<AccountSortField>>({ field: 'updated', direction: 'desc' })

  const idBase = useId().replace(/:/g, '')
  const usersCaptionId = `${idBase}-users-caption`
  const accountsCaptionId = `${idBase}-accounts-caption`
  const reviewUsersCaptionId = `${idBase}-review-users-caption`
  const reviewAccountsCaptionId = `${idBase}-review-accounts-caption`
  const newUserSubjectId = `${idBase}-new-user-subject`
  const newUserEmailId = `${idBase}-new-user-email`
  const newUserDisplayNameId = `${idBase}-new-user-displayName`
  const editUserSubjectId = `${idBase}-edit-user-subject`
  const editUserEmailId = `${idBase}-edit-user-email`
  const editUserDisplayNameId = `${idBase}-edit-user-displayName`
  const createAccountIds = {
    name: `${idBase}-create-account-name`,
    description: `${idBase}-create-account-description`,
    owner: `${idBase}-create-account-owner`,
    contact: `${idBase}-create-account-contact`,
    expiresAt: `${idBase}-create-account-expiresAt`,
    rotationDays: `${idBase}-create-account-rotationDays`,
  }
  const editAccountIds = {
    name: `${idBase}-edit-account-name`,
    description: `${idBase}-edit-account-description`,
    owner: `${idBase}-edit-account-owner`,
    contact: `${idBase}-edit-account-contact`,
    expiresAt: `${idBase}-edit-account-expiresAt`,
    rotationDays: `${idBase}-edit-account-rotationDays`,
  }
  const onboardScopeTier = initialBindingScopeTier(projects, domains, activeProject, activeDomain, applicationRepository)
  const [userForm, setUserForm] = useState<UserForm>(EMPTY_USER_FORM)
  // Set when onboarding an Entra object ID failed because that identity was
  // offboarded; a system administrator can then explicitly restore it.
  const [offboardedConflict, setOffboardedConflict] = useState(false)
  const [restoreOffboarded, setRestoreOffboarded] = useState(false)
  const onboardSubjectRef = useRef("")
  onboardSubjectRef.current = userForm.subject.trim()
  const [editUserForm, setEditUserForm] = useState<UserForm>(EMPTY_USER_FORM)
  const [onboardDirty, setOnboardDirty] = useState({ subject: false, email: false })
  const [onboardTouched, setOnboardTouched] = useState({ subject: false, email: false })
  const [onboardSubmitAttempted, setOnboardSubmitAttempted] = useState(false)
  const [editUserDirty, setEditUserDirty] = useState({ subject: false, email: false })
  const [editUserTouched, setEditUserTouched] = useState({ subject: false, email: false })
  const [editUserSubmitAttempted, setEditUserSubmitAttempted] = useState(false)
  const [createAccountDirty, setCreateAccountDirty] = useState({ name: false, contact: false, rotationDays: false })
  const [createAccountTouched, setCreateAccountTouched] = useState({ name: false, contact: false, rotationDays: false })
  const [createAccountSubmitAttempted, setCreateAccountSubmitAttempted] = useState(false)
  const [editAccountDirty, setEditAccountDirty] = useState({ name: false, contact: false, rotationDays: false })
  const [editAccountTouched, setEditAccountTouched] = useState({ name: false, contact: false, rotationDays: false })
  const [editAccountSubmitAttempted, setEditAccountSubmitAttempted] = useState(false)
  const [onboardBindingDrafts, setOnboardBindingDrafts] = useState<UserBindingForm[]>(() => initialUserBindingDrafts(projects, domains, activeProject, activeDomain, applicationRepository))
  // Compare against the highest scope tier seeded before user input.
  const [onboardBaselineSignature, setOnboardBaselineSignature] = useState(() => userDraftSignature(EMPTY_USER_FORM, onboardBindingDrafts))
  const onboardSeededTierRef = useRef(onboardScopeTier)
  const [editBindingDrafts, setEditBindingDrafts] = useState<UserBindingForm[]>([])
  const [selectedUserEditMode, setSelectedUserEditMode] = useState(false)
  const savedActivityDraftRef = useRef<AuditTrailFilterForm>(emptyAuditTrailFilter(activeDomain?.id || '', activeProject?.id || ''))
  const savedActivityAppliedRef = useRef<AuditTrailFilterForm>(emptyAuditTrailFilter(activeDomain?.id || '', activeProject?.id || ''))
  const savedActivitySnapshotRef = useRef<string>(new Date().toISOString())
  const [activityFilterForRail, setActivityFilterForRail] = useState<AuditTrailFilterForm>(
    () => emptyAuditTrailFilter(activeDomain?.id || '', activeProject?.id || ''),
  )
  const [activityStreamMeta, setActivityStreamMeta] = useState({
    count: 0,
    loading: canViewUserActivity && activeTab === 'activity' && activitySubTab === 'events',
    hasMore: false,
    loadFailed: false,
    hasSettled: false,
  })
  const activityWorkspaceRef = useRef(`${activeDomain?.id || ''}:${activeProject?.id || ''}`)
  useEffect(() => {
    const workspace = `${activeDomain?.id || ''}:${activeProject?.id || ''}`
    if (activityWorkspaceRef.current === workspace) return
    activityWorkspaceRef.current = workspace
    const reset = emptyAuditTrailFilter(activeDomain?.id || '', activeProject?.id || '')
    savedActivityDraftRef.current = reset
    savedActivityAppliedRef.current = reset
    savedActivitySnapshotRef.current = new Date().toISOString()
    setActivityFilterForRail(reset)
  }, [activeDomain?.id, activeProject?.id])
  const [activityUsage, setActivityUsage] = useState<Awaited<ReturnType<typeof api.getAuthUserActivity>>['usage'] | null>(null)
  const [accessReview, setAccessReview] = useState<DashboardAccessReviewResponse | null>(null)
  const [accessReviewLoading, setAccessReviewLoading] = useState(false)
  const [accessReviewError, setAccessReviewError] = useState('')
  const [form, setForm] = useState<ServiceAccountForm>(() => buildPresetForm(presetByID('ci'), activeProject?.id))
  const [accountCreationBaseline, setAccountCreationBaseline] = useState<ServiceAccountForm>(() => buildPresetForm(presetByID('ci'), activeProject?.id))
  const [loading, setLoading] = useState(true)
  const [usersLoading, setUsersLoading] = useState(true)
  const [accountsLoadFailed, setAccountsLoadFailed] = useState(false)
  const [usersLoadFailed, setUsersLoadFailed] = useState(false)
  const [actionError, setActionError] = useState('')
  const [actionMessage, setActionMessage] = useState('')
  const [userActionError, setUserActionError] = useState('')
  const [userActionMessage, setUserActionMessage] = useState('')
  const [issuedKey, setIssuedKey] = useState<IssuedKeyState | null>(null)
  const [copyMessage, setCopyMessage] = useState('')
  const [accountEditMode, setAccountEditMode] = useState(false)
  const [editAccountForm, setEditAccountForm] = useState<ServiceAccountForm>(() => buildPresetForm(presetByID('ci')))
  const [accessMutationBusy, setAccessMutationBusy] = useState(false)
  const accountsLoadGenerationRef = useRef(0)
  const usersLoadGenerationRef = useRef(0)
  const accessReviewLoadGenerationRef = useRef(0)
  const accessMutationInFlightRef = useRef(false)
  const authoritativeAccountsRef = useRef(new Map<string, AuthoritativeEntity<DashboardServiceAccount>>())
  const deletedAccountIDsRef = useRef(new Set<string>())
  const authoritativeUsersRef = useRef(new Map<string, AuthoritativeEntity<DashboardUser>>())
  const deletedUserIDsRef = useRef(new Set<string>())
  const editingUserIDRef = useRef('')
  const editingUserSnapshotRef = useRef<DashboardUser | null>(null)
  const entraUserEditBaselineRef = useRef<{ userID: string; bindings: DashboardUserRoleBinding[]; profile: UserForm } | null>(null)
  const hasTopbarContributionProvider = useHasTopbarContributionProvider()

  const selectedUser = useMemo(() => users.find(user => user.id === selectedUserID) || null, [selectedUserID, users])
  const selectedUserRef = useRef(selectedUser)
  selectedUserRef.current = selectedUser
  const selectedUserDraftDirtyRef = useRef(false)
  const selectedAccount = useMemo(() => accounts.find(account => account.id === selectedAccountID) || null, [accounts, selectedAccountID])
  const selectedAccountRef = useRef(selectedAccount)
  selectedAccountRef.current = selectedAccount
  const selectedAccountDraftDirtyRef = useRef(false)
  const userBuckets = useMemo(() => activityUsage?.by_user || [], [activityUsage?.by_user])
  const accessWorkspaceAvailable = canUseUsers || canManageServiceAccounts || canViewUserActivity
  const onboardSubjectInvalid = !userForm.subject.trim()
  const onboardEmailInvalid = !isValidOptionalEmail(userForm.email)
  const editUserSubjectInvalid = !editUserForm.subject.trim()
  const editUserEmailInvalid = !isValidOptionalEmail(editUserForm.email)
  const accountNameInvalid = !form.name.trim()
  const accountContactInvalid = !isValidOptionalEmail(form.contact)
  const editAccountNameInvalid = !editAccountForm.name.trim()
  const editAccountContactInvalid = !isValidOptionalEmail(editAccountForm.contact)
  const accountRotationError = rotationDaysError(form.rotationDays)
  const editAccountRotationError = rotationDaysError(editAccountForm.rotationDays, { allowZero: true })

  const showOnboardSubjectError = (onboardTouched.subject || onboardSubmitAttempted) && onboardSubjectInvalid
  const showOnboardEmailError = (onboardTouched.email || onboardSubmitAttempted) && onboardEmailInvalid
  const showEditUserSubjectError = canManageUserLifecycle && (editUserTouched.subject || editUserSubmitAttempted) && editUserSubjectInvalid
  const showEditUserEmailError = canManageUserLifecycle && (editUserTouched.email || editUserSubmitAttempted) && editUserEmailInvalid
  const showCreateAccountNameError = (createAccountTouched.name || createAccountSubmitAttempted) && accountNameInvalid
  const showCreateAccountContactError = (createAccountTouched.contact || createAccountSubmitAttempted) && accountContactInvalid
  const showCreateAccountRotationError = Boolean(accountRotationError) && (createAccountTouched.rotationDays || createAccountSubmitAttempted)
  const showEditAccountNameError = (editAccountTouched.name || editAccountSubmitAttempted) && editAccountNameInvalid
  const showEditAccountContactError = (editAccountTouched.contact || editAccountSubmitAttempted) && editAccountContactInvalid
  const showEditAccountRotationError = Boolean(editAccountRotationError) && (editAccountTouched.rotationDays || editAccountSubmitAttempted)
  const userListScopeKey = dataSignature({
    domainID: userFilters.domainID,
    projectID: userFilters.projectID,
    query: userFilters.query.trim(),
    role: userFilters.role,
    status: userFilters.status,
  })
  const currentUserListScopeRef = useRef(userListScopeKey)
  currentUserListScopeRef.current = userListScopeKey
  const currentUserFilterContextRef = useRef({
    applicationRepository,
    domains,
    filters: userFilters,
    projects,
  })
  currentUserFilterContextRef.current = {
    applicationRepository,
    domains,
    filters: userFilters,
    projects,
  }
  // Attention summary for the access-review badge: flagged principals + recent denials.
  const accessReviewAttention = useMemo(() => {
    if (!accessReview) return null
    const accountsFlagged = accessReview.service_accounts.length
    const usersFlagged = accessReview.users.length
    const denials = accessReview.recent_denials || 0
    const total = accountsFlagged + usersFlagged + denials
    return total > 0 ? { accountsFlagged, usersFlagged, denials, total } : null
  }, [accessReview])

  const roleFilterOptions = useMemo(() => uniqueValues([
    ...GLOBAL_ROLE_OPTIONS.map(option => option.id),
    ...users.flatMap(user => userRoleList(user)),
    ...accounts.flatMap(account => accountRoleList(account)),
  ]), [accounts, users])

  const scopeFilterOptions = useMemo(() => uniqueValues([
    ...SCOPE_OPTIONS.map(option => option.id),
    ...accounts.flatMap(account => account.scopes || []),
  ]), [accounts])

  const filteredUsers = useMemo(() => {
    const filtered = users.filter(user => {
      const roles = userRoleList(user)
      const accessLabels = userAccessLabels(user, projects, domains, applicationRepository)
      const usage = usageForUser(user, userBuckets)
      if (userFilters.status === 'active' && !user.active) return false
      if (userFilters.status === 'disabled' && user.active) return false
      if (userFilters.role && !roles.includes(userFilters.role)) return false
      if (!userMatchesDomain(user, userFilters.domainID, projects)) return false
      if (!userMatchesProject(user, userFilters.projectID)) return false
      return includesQuery([
        user.subject,
        user.email,
        user.display_name,
        userStatusBadge(user).label,
        ...roles.map(role => ROLE_LABELS[role] || role),
        ...accessLabels,
        usageSummary(usage),
      ], userFilters.query)
    })

    return stableSort(filtered, (a, b) => {
      const usageA = usageForUser(a, userBuckets)
      const usageB = usageForUser(b, userBuckets)
      const valueFor = (user: DashboardUser, usage?: UsageAccountingBucket): string | number => {
        switch (userSort.field) {
          case 'status': return user.active ? 'Active' : 'Disabled'
          case 'email': return user.email || ''
          case 'roles': return formatRoleList(userRoleList(user))
          case 'access': return userAccessLabels(user, projects, domains, applicationRepository).join(' ')
          case 'last_seen': return timestampValue(user.last_seen_at)
          case 'created': return timestampValue(user.created_at)
          case 'updated': return timestampValue(user.updated_at)
          case 'usage': return usage?.vuser_seconds || 0
          case 'user':
          default:
            return user.display_name || user.email || user.subject
        }
      }
      return comparePrimitive(valueFor(a, usageA), valueFor(b, usageB), userSort.direction)
    })
  }, [applicationRepository, domains, projects, userBuckets, userFilters, userSort, users])

  const filteredAccounts = useMemo(() => {
    const filtered = accounts.filter(account => {
      const roles = accountRoleList(account)
      const accessLabels = accountAccessLabels(account, projects, domains)
      const statusKeys = accountStatusKeys(account)
      if (accountFilters.status && !statusKeys.includes(accountFilters.status)) return false
      if (accountFilters.role && !roles.includes(accountFilters.role)) return false
      if (accountFilters.scope && !(account.scopes || []).includes(accountFilters.scope)) return false
      if (!accountMatchesDomain(account, accountFilters.domainID, projects)) return false
      if (!accountMatchesProject(account, accountFilters.projectID)) return false
      return includesQuery([
        account.name,
        account.description,
        ...roles.map(role => ROLE_LABELS[role] || role),
        ...accessLabels,
        ...(account.scopes || []),
        ...accountBadges(account).map(badge => badge.label),
      ], accountFilters.query)
    })

    return stableSort(filtered, (a, b) => {
      const valueFor = (account: DashboardServiceAccount): string | number => {
        switch (accountSort.field) {
          case 'status': return accountBadges(account)[0]?.label || ''
          case 'roles': return formatRoleList(accountRoleList(account))
          case 'access': return accountAccessLabels(account, projects, domains).join(' ')
          case 'scopes': return (account.scopes || ['automation:*']).join(' ')
          case 'last_used': return timestampValue(account.last_used_at)
          case 'rotation_due': return timestampValue(account.rotation_due_at)
          case 'expires': return timestampValue(account.expires_at)
          case 'updated': return timestampValue(account.updated_at)
          case 'account':
          default:
            return account.name
        }
      }
      return comparePrimitive(valueFor(a), valueFor(b), accountSort.direction)
    })
  }, [accountFilters, accountSort, accounts, domains, projects])


  const loadAccounts = useCallback(async () => {
    const requestGeneration = ++accountsLoadGenerationRef.current
    const isCurrentRequest = () => accountsLoadGenerationRef.current === requestGeneration
    if (!canManageServiceAccounts) {
      if (isCurrentRequest()) {
        setAccounts([])
        setAccountsLoaded(false)
        setAccountsLoadFailed(false)
        setLoading(false)
      }
      return
    }
    setLoading(true)
    try {
      const response = await api.listAuthServiceAccounts()
      if (!isCurrentRequest()) return
      const reconciled = reconcileAuthoritativeEntities(
        response.service_accounts || [],
        authoritativeAccountsRef.current,
        deletedAccountIDsRef.current,
      )
      setAccounts(reconciled.entities)
      setAccountsLoaded(true)
      setActionError('')
      setAccountsLoadFailed(false)
    } catch (error: unknown) {
      if (!isCurrentRequest()) return
      setActionError(getErrorMessage(error, 'Unable to load service accounts'))
      setAccountsLoadFailed(true)
    } finally {
      if (isCurrentRequest()) setLoading(false)
    }
  }, [api, canManageServiceAccounts])

  const loadUsers = useCallback(async () => {
    const requestGeneration = ++usersLoadGenerationRef.current
    const isCurrentRequest = () => usersLoadGenerationRef.current === requestGeneration
    usersLoadingMoreRef.current = false
    setUsersLoadingMore(false)
    setUsersExhausted(false)
    if (!canUseUsers) {
      if (isCurrentRequest()) {
        setUsers([])
        setUsersTotal(0)
        setUsersLoadFailed(false)
        setUsersLoading(false)
      }
      return
    }
    setUsersLoading(true)
    try {
      const requestFilter: { q?: string; active?: string; role?: string; domain_id?: string; project_id?: string; limit: number; offset: number } = { limit: USER_BATCH_SIZE, offset: 0 }
      const query = userFilters.query.trim()
      if (query) requestFilter.q = query
      if (userFilters.status === 'active') requestFilter.active = 'true'
      if (userFilters.status === 'disabled') requestFilter.active = 'false'
      if (userFilters.role) requestFilter.role = userFilters.role
      if (userFilters.domainID) requestFilter.domain_id = userFilters.domainID
      if (userFilters.projectID) requestFilter.project_id = userFilters.projectID
      const response = await api.listAuthUsers(requestFilter)
      if (!isCurrentRequest()) return
      const reconciled = reconcileAuthoritativeEntities(
        response.users || [],
        authoritativeUsersRef.current,
        deletedUserIDsRef.current,
        userListScopeKey,
      )
      const usersForDisplay = [...reconciled.entities]
      const editingUser = editingUserSnapshotRef.current
      if (editingUser) {
        const loadedEditingUser = usersForDisplay.find(user => user.id === editingUser.id)
        if (loadedEditingUser) {
          editingUserSnapshotRef.current = loadedEditingUser
        } else if (!deletedUserIDsRef.current.has(editingUser.id)) {
          usersForDisplay.push(editingUser)
        }
      }
      setUsers(usersForDisplay)
      const serverTotal = typeof response.total === 'number' ? response.total : (response.users || []).length
      const visibleRangeFloor = reconciled.entities.length
      const total = Math.max(
        0,
        serverTotal - reconciled.deletedFromResponse,
        visibleRangeFloor,
      )
      setUsersTotal(total)
      if (!requestFilter.q && !requestFilter.active && !requestFilter.role && !requestFilter.domain_id && !requestFilter.project_id) setAllUsersTotal(total)
      setUserActionError('')
      setUsersLoadFailed(false)
    } catch (error: unknown) {
      if (!isCurrentRequest()) return
      setUserActionError(getErrorMessage(error, 'Unable to load users'))
      setUsersLoadFailed(true)
    } finally {
      if (isCurrentRequest()) setUsersLoading(false)
    }
  }, [api, canUseUsers, userFilters.domainID, userFilters.projectID, userFilters.query, userFilters.role, userFilters.status, userListScopeKey])
  const currentLoadUsersRef = useRef(loadUsers)
  currentLoadUsersRef.current = loadUsers
  const loadCurrentUsers = useCallback(() => currentLoadUsersRef.current(), [])

  const loadMoreUsers = useCallback(async () => {
    if (!canUseUsers || usersLoading || usersLoadingMoreRef.current || usersExhausted || users.length >= usersTotal) return
    const requestGeneration = usersLoadGenerationRef.current
    const isCurrentRequest = () => usersLoadGenerationRef.current === requestGeneration
    usersLoadingMoreRef.current = true
    setUsersLoadingMore(true)
    try {
      const requestFilter: { q?: string; active?: string; role?: string; domain_id?: string; project_id?: string; limit: number; offset: number } = {
        limit: USER_BATCH_SIZE,
        offset: users.length,
      }
      const query = userFilters.query.trim()
      if (query) requestFilter.q = query
      if (userFilters.status === 'active') requestFilter.active = 'true'
      if (userFilters.status === 'disabled') requestFilter.active = 'false'
      if (userFilters.role) requestFilter.role = userFilters.role
      if (userFilters.domainID) requestFilter.domain_id = userFilters.domainID
      if (userFilters.projectID) requestFilter.project_id = userFilters.projectID
      const response = await api.listAuthUsers(requestFilter)
      if (!isCurrentRequest()) return
      const rawUsers = response.users || []
      const reconciled = reconcileAuthoritativeEntities(
        rawUsers,
        authoritativeUsersRef.current,
        deletedUserIDsRef.current,
        userListScopeKey,
      )
      setUsers(prev => {
        const seen = new Set(prev.map(user => user.id))
        return [...prev, ...reconciled.entities.filter(user => !seen.has(user.id))]
      })
      if (rawUsers.length === 0) setUsersExhausted(true)
      const serverTotal = typeof response.total === 'number' ? response.total : users.length + rawUsers.length
      const visibleRangeFloor = users.length + reconciled.entities.length
      setUsersTotal(Math.max(0, serverTotal - reconciled.deletedFromResponse, visibleRangeFloor))
      setUserActionError('')
    } catch (error: unknown) {
      if (!isCurrentRequest()) return
      setUserActionError(getErrorMessage(error, 'Unable to load users'))
    } finally {
      if (isCurrentRequest()) {
        usersLoadingMoreRef.current = false
        setUsersLoadingMore(false)
      }
    }
  }, [api, canUseUsers, userFilters.domainID, userFilters.projectID, userFilters.query, userFilters.role, userFilters.status, userListScopeKey, users.length, usersExhausted, usersLoading, usersTotal])

  const { scrollRef: usersScrollRef, handleScroll: handleUsersScroll } = useInfiniteScrollTrigger<HTMLDivElement>({
    hasMore: !usersExhausted && users.length < usersTotal,
    loading: usersLoading || usersLoadingMore,
    onLoadMore: () => { void loadMoreUsers() },
    contentCount: users.length,
  })

  const activityUsageWorkspaceKey = `${activeDomain?.id || ''}:${activeProject?.id || ''}`
  const loadedActivityUsageWorkspaceRef = useRef('')
  useEffect(() => {
    if (!canViewUserActivity) {
      loadedActivityUsageWorkspaceRef.current = ''
      setActivityUsage(null)
      setSelectedActivity(null)
      setActivityStreamMeta({ count: 0, loading: false, hasMore: false, loadFailed: false, hasSettled: false })
      return
    }
    if (activeTab === 'activity' && activitySubTab === 'events') return
    if (loadedActivityUsageWorkspaceRef.current === activityUsageWorkspaceKey) return
    let cancelled = false
    void api.getAuthUserActivity({
      domain_id: activeDomain?.id || undefined,
      project_id: activeProject?.id || undefined,
      offset: 0,
    }).then(response => {
      if (cancelled) return
      loadedActivityUsageWorkspaceRef.current = activityUsageWorkspaceKey
      if (response.usage) setActivityUsage(response.usage)
      const count = (response.events || []).length
      setActivityStreamMeta(prev => (
        prev.count === count && prev.hasSettled && !prev.loadFailed
          ? prev
          : { count, loading: false, hasMore: response.has_more ?? count === 50, loadFailed: false, hasSettled: true }
      ))
    }).catch(() => undefined)
    return () => {
      cancelled = true
    }
  }, [activeDomain?.id, activeProject?.id, activeTab, activitySubTab, activityUsageWorkspaceKey, api, canViewUserActivity])

  const loadAccessReview = useCallback(async () => {
    const requestGeneration = ++accessReviewLoadGenerationRef.current
    const isCurrentRequest = () => accessReviewLoadGenerationRef.current === requestGeneration
    // The report endpoint is gated by user-lifecycle admin.
    if (!canManageUserLifecycle) {
      if (isCurrentRequest()) {
        setAccessReview(null)
        setAccessReviewError('')
        setAccessReviewLoading(false)
      }
      return
    }
    setAccessReviewLoading(true)
    try {
      const response = await api.getAccessReview()
      if (!isCurrentRequest()) return
      setAccessReview(response)
      setAccessReviewError('')
    } catch (error: unknown) {
      if (!isCurrentRequest()) return
      setAccessReviewError(getErrorMessage(error, 'Unable to load access review'))
      setAccessReview(null)
    } finally {
      if (isCurrentRequest()) setAccessReviewLoading(false)
    }
  }, [api, canManageUserLifecycle])

  useEffect(() => {
    if (canManageUserLifecycle) return
    accessReviewLoadGenerationRef.current += 1
    setAccessReview(null)
    setAccessReviewError('')
    setAccessReviewLoading(false)
  }, [canManageUserLifecycle])

  useEffect(() => () => {
    accessReviewLoadGenerationRef.current += 1
  }, [])

  useEffect(() => {
    if (activeTab === 'activity' && activitySubTab === 'review' && canManageUserLifecycle && !accessReview && !accessReviewError && !accessReviewLoading) {
      void loadAccessReview()
    }
  }, [activeTab, activitySubTab, accessReview, accessReviewError, accessReviewLoading, canManageUserLifecycle, loadAccessReview])

  // Admins get the access-review posture eagerly (for the attention badge) and refetched on
  // each `access_review_changed` ping, regardless of which tab is open.
  useEffect(() => {
    if (canManageUserLifecycle) {
      void loadAccessReview()
    }
  }, [canManageUserLifecycle, accessReviewRefreshSignal, loadAccessReview])

  useEffect(() => {
    if (effectiveAccessLoading) return
    const permittedView = normalizePermittedAccessView(currentAccessView, {
      canUseUsers,
      canManageDirectory,
      canManageUserLifecycle,
      canManageServiceAccounts,
      canViewUserActivity,
    })
    if (permittedView !== currentAccessView) {
      setAccessView(permittedView, { replace: true })
    }
  }, [
    canManageDirectory,
    canManageServiceAccounts,
    canManageUserLifecycle,
    canUseUsers,
    canViewUserActivity,
    currentAccessView,
    effectiveAccessLoading,
    setAccessView,
  ])

  useEffect(() => {
    void loadAccounts()
    return () => {
      accountsLoadGenerationRef.current += 1
    }
  }, [loadAccounts])

  const mountedRef = useRef(true)
  const pendingPostGuardIssuedKeyRef = useRef<IssuedKeyState | null>(null)
  const needsAccountPostSaveFlushRef = useRef(false)
  const inFlightCreateUserRef = useRef<{ promise: Promise<boolean>; fromGuard: boolean; cancelledByDiscard: boolean } | null>(null)
  const inFlightUpdateUserRef = useRef<{ promise: Promise<boolean>; userID: string; cancelledByDiscard: boolean } | null>(null)
  const inFlightCreateAccountRef = useRef<{ promise: Promise<boolean>; deferIssuedKey: boolean; cancelledByDiscard: boolean } | null>(null)
  const inFlightUpdateAccountRef = useRef<{ promise: Promise<boolean>; accountID: string; cancelledByDiscard: boolean } | null>(null)
  const activeAccessMutationPromiseRef = useRef<Promise<unknown> | null>(null)
  const guardDiscardGenRef = useRef(0)
  const editUserSessionGenRef = useRef(0)
  const editAccountSessionGenRef = useRef(0)
  const currentAccessViewRef = useRef(currentAccessView)
  currentAccessViewRef.current = currentAccessView
  const setUserSubTabRef = useRef(setUserSubTab)
  setUserSubTabRef.current = setUserSubTab
  const setServiceAccountSubTabRef = useRef(setServiceAccountSubTab)
  setServiceAccountSubTabRef.current = setServiceAccountSubTab
  const flushDeferredAccountPostSave = useCallback(() => {
    if (!needsAccountPostSaveFlushRef.current) return
    needsAccountPostSaveFlushRef.current = false
    if (!mountedRef.current) return
    if (currentAccessViewRef.current === 'create-account') {
      setServiceAccountSubTabRef.current('existing')
    }
    const pendingKey = pendingPostGuardIssuedKeyRef.current
    pendingPostGuardIssuedKeyRef.current = null
    if (pendingKey) {
      setCopyMessage('')
      setIssuedKey(pendingKey)
    }
  }, [])
  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      needsAccountPostSaveFlushRef.current = false
      pendingPostGuardIssuedKeyRef.current = null
    }
  }, [])

  useEffect(() => {
    void loadUsers()
    return () => {
      usersLoadGenerationRef.current += 1
    }
  }, [loadUsers])

  useEffect(() => {
    if (users.length === 0) {
      setSelectedUserID('')
      return
    }
    if (!selectedUserID || !users.some(user => user.id === selectedUserID)) {
      setSelectedUserID(users[0].id)
    }
  }, [selectedUserID, users])

  useEffect(() => {
    if (accounts.length === 0) {
      setSelectedAccountID('')
      return
    }
    if (!selectedAccountID || !accounts.some(account => account.id === selectedAccountID)) {
      setSelectedAccountID(accounts[0].id)
    }
  }, [accounts, selectedAccountID])

  useEffect(() => {
    if (!selectedUserEditMode || !editingUserIDRef.current || editingUserIDRef.current === selectedUserID) return
    invalidateEditSession(editUserSessionGenRef, inFlightUpdateUserRef)
    editingUserIDRef.current = ''
    editingUserSnapshotRef.current = null
    entraUserEditBaselineRef.current = null
    selectedUserDraftDirtyRef.current = false
    markGuardClean('access-selected-user-edit-draft')
    setSelectedUserEditMode(false)
  }, [markGuardClean, selectedUserEditMode, selectedUserID])

  // Leave edit mode whenever a different account is selected (mirroring Users), so
  // refreshing the same edited account preserves the active form without losing edits.
  useEffect(() => {
    if (!accountEditMode || !editingAccountIDRef.current || editingAccountIDRef.current === selectedAccountID) return
    invalidateEditSession(editAccountSessionGenRef, inFlightUpdateAccountRef)
    editingAccountIDRef.current = ''
    selectedAccountDraftDirtyRef.current = false
    markGuardClean('access-selected-service-account-edit-draft')
    setAccountEditMode(false)
  }, [accountEditMode, markGuardClean, selectedAccountID])

  useEffect(() => {
    if (userEditorFocusRequest && selectedUserEditMode) {
      userEditorHeadingRef.current?.focus({ preventScroll: true })
      userEditorHeadingRef.current?.scrollIntoView?.({ block: 'nearest' })
    }
  }, [selectedUserEditMode, userEditorFocusRequest])

  useEffect(() => {
    if (accountEditorFocusRequest && accountEditMode) {
      accountEditorHeadingRef.current?.focus({ preventScroll: true })
      accountEditorHeadingRef.current?.scrollIntoView?.({ block: 'nearest' })
    }
  }, [accountEditMode, accountEditorFocusRequest])

  const seedEditUserForm = useCallback((user: DashboardUser | null) => {
    setEditUserDirty({ subject: false, email: false })
    setEditUserTouched({ subject: false, email: false })
    setEditUserSubmitAttempted(false)
    if (!user) {
      setEditUserForm({ subject: '', email: '', displayName: '' })
      setEditBindingDrafts([])
      return
    }
    setEditUserForm(userEditProfile(user))
    setEditBindingDrafts((user.bindings || []).map(userBindingDraftFromBinding))
  }, [])

  useEffect(() => {
    if (selectedUserEditMode) return
    seedEditUserForm(selectedUser ?? null)
  }, [seedEditUserForm, selectedUser, selectedUserEditMode])

  useEffect(() => {
    if (onboardScopeTier <= onboardSeededTierRef.current) return
    if (userDraftSignature(userForm, onboardBindingDrafts) !== onboardBaselineSignature) {
      onboardSeededTierRef.current = 3
      return
    }
    const seeded = initialUserBindingDrafts(projects, domains, activeProject, activeDomain, applicationRepository)
    onboardSeededTierRef.current = onboardScopeTier
    setOnboardBaselineSignature(userDraftSignature(EMPTY_USER_FORM, seeded))
    setOnboardBindingDrafts(seeded)
  }, [activeDomain, activeProject, applicationRepository, domains, onboardBaselineSignature, onboardBindingDrafts, onboardScopeTier, projects, userForm])

  const userMatchesCurrentServerFilters = (user: DashboardUser) => {
    const {
      applicationRepository: currentApplicationRepository,
      domains: currentDomains,
      filters,
      projects: currentProjects,
    } = currentUserFilterContextRef.current
    if (filters.status === 'active' && !user.active) return false
    if (filters.status === 'disabled' && user.active) return false
    const roles = userRoleList(user)
    if (filters.role && !roles.includes(filters.role)) return false
    if (!userMatchesDomain(user, filters.domainID, currentProjects)) return false
    if (!userMatchesProject(user, filters.projectID)) return false
    return includesQuery([
      user.subject,
      user.email,
      user.display_name,
      ...roles,
      ...userAccessLabels(user, currentProjects, currentDomains, currentApplicationRepository),
    ], filters.query)
  }

  const publishAuthoritativeUser = (user: DashboardUser, listScope = currentUserListScopeRef.current) => {
    if (!user?.id) return
    usersLoadGenerationRef.current += 1
    deletedUserIDsRef.current.delete(user.id)
    authoritativeUsersRef.current.set(user.id, {
      entity: user,
      listScope: userMatchesCurrentServerFilters(user) ? listScope : null,
      isSatisfiedBy: (serverUser, authoritativeUser) => userMutationStateSignature(serverUser) === userMutationStateSignature(authoritativeUser),
    })
    setUsers(prev => prev.some(existing => existing.id === user.id)
      ? prev.map(existing => existing.id === user.id ? user : existing)
      : [user, ...prev])
  }

  const publishDeletedUser = (userID: string) => {
    usersLoadGenerationRef.current += 1
    authoritativeUsersRef.current.delete(userID)
    deletedUserIDsRef.current.add(userID)
    setUsers(prev => prev.filter(user => user.id !== userID))
  }

  const publishAuthoritativeAccount = (account: DashboardServiceAccount) => {
    if (!account?.id) return
    accountsLoadGenerationRef.current += 1
    deletedAccountIDsRef.current.delete(account.id)
    authoritativeAccountsRef.current.set(account.id, {
      entity: account,
      isSatisfiedBy: (serverAccount, authoritativeAccount) => accountMutationStateSignature(serverAccount) === accountMutationStateSignature(authoritativeAccount),
    })
    setAccounts(prev => prev.some(existing => existing.id === account.id)
      ? prev.map(existing => existing.id === account.id ? account : existing)
      : [account, ...prev])
  }

  const publishDeletedAccount = (accountID: string) => {
    accountsLoadGenerationRef.current += 1
    authoritativeAccountsRef.current.delete(accountID)
    deletedAccountIDsRef.current.add(accountID)
    setAccounts(prev => prev.filter(account => account.id !== accountID))
  }

  const runAccessMutation = async (operation: () => Promise<void>): Promise<boolean> => {
    if (accessMutationInFlightRef.current) return false
    accessMutationInFlightRef.current = true
    setAccessMutationBusy(true)
    const pendingOperation = operation()
    activeAccessMutationPromiseRef.current = pendingOperation
    try {
      await pendingOperation
      return true
    } finally {
      if (activeAccessMutationPromiseRef.current === pendingOperation) {
        activeAccessMutationPromiseRef.current = null
      }
      accessMutationInFlightRef.current = false
      setAccessMutationBusy(false)
    }
  }

  const awaitSettlingMutation = async (sessionGenRef: { current: number }): Promise<boolean> => {
    const waitGen = sessionGenRef.current
    while (accessMutationInFlightRef.current && activeAccessMutationPromiseRef.current) {
      await activeAccessMutationPromiseRef.current
      if (!mountedRef.current || sessionGenRef.current !== waitGen) return false
    }
    return mountedRef.current && sessionGenRef.current === waitGen
  }

  const applyPreset = (preset: PurposePreset) => {
    setForm(buildPresetForm(preset, activeProject?.id))
    setCreateAccountDirty({ name: false, contact: false, rotationDays: false })
    setCreateAccountTouched({ name: false, contact: false, rotationDays: false })
    setCreateAccountSubmitAttempted(false)
    setActionError('')
    setActionMessage('')
  }

  const createUser = async (options?: { fromGuard?: boolean }): Promise<boolean> => {
    if (options?.fromGuard && inFlightCreateUserRef.current && !inFlightCreateUserRef.current.cancelledByDiscard) {
      inFlightCreateUserRef.current.fromGuard = true
      return inFlightCreateUserRef.current.promise
    }
    if (options?.fromGuard && accessMutationInFlightRef.current) {
      if (!(await awaitSettlingMutation(guardDiscardGenRef))) return false
    }
    if (accessMutationInFlightRef.current) return false
    setOnboardSubmitAttempted(true)
    if (!canManageUserLifecycle) {
      setUserActionError('Current session cannot manage users.')
      setUserActionMessage('')
      return false
    }
    if (!userForm.subject.trim()) {
      setUserActionError('Subject is required.')
      setUserActionMessage('')
      document.getElementById(newUserSubjectId)?.focus()
      return false
    }
    if (onboardEmailInvalid) {
      setUserActionError('Enter a valid email address before creating the user.')
      setUserActionMessage('')
      document.getElementById(newUserEmailId)?.focus()
      return false
    }
    const bindingDrafts = entra
      ? onboardBindingDrafts.map(draft => ({ ...draft, scopeID: draft.scopeID.trim() }))
      : onboardBindingDrafts
    if (entra && bindingDrafts.some(draft => !isValidUserBindingDraft(draft))) {
      setUserActionError('Enter a scope ID for each grant before creating the user.')
      setUserActionMessage('')
      return false
    }
    const initialBindings = normalizedUserBindingDrafts(bindingDrafts)
    if (initialBindings.length === 0) {
      setUserActionError('Choose at least one initial role binding.')
      setUserActionMessage('')
      return false
    }
    const submittedSubject = userForm.subject.trim()
    const tracker = {
      promise: Promise.resolve(false),
      fromGuard: Boolean(options?.fromGuard),
      cancelledByDiscard: false,
    }
    tracker.promise = (async () => {
      let succeeded = false
      try {
        await runAccessMutation(async () => {
          try {
            const user = await api.onboardAuthUser({
              ...(entra ? { entra_object_id: userForm.subject.trim() } : { subject: userForm.subject.trim() }),
              ...(entra && offboardedConflict && restoreOffboarded ? { restore_offboarded: true } : {}),
              email: userForm.email.trim() || undefined,
              display_name: userForm.displayName.trim() || undefined,
              bindings: initialBindings.map(binding => ({
                scope_type: binding.scopeType,
                scope_id: binding.scopeType === 'global' ? undefined : binding.scopeID,
                role: binding.role,
              })),
            })
            publishAuthoritativeUser(user)
            if (userMatchesCurrentServerFilters(user)) setUsersTotal(total => total + 1)
            setAllUsersTotal(total => total !== undefined ? total + 1 : undefined)
            if (tracker.cancelledByDiscard) {
              await loadCurrentUsers()
              return
            }
            setSelectedUserID(user.id)
            openRightRailDetails()
            // The draft is saved: clear it before switching tabs. The tab switch is a
            // guarded route change that reads the dirty flag synchronously, before
            // React re-renders, so a stale flag would raise "Unsaved changes" right
            // after a successful create (and offer to create the user again).
            resetOnboardDrafts()
            onboardDraftDirtyRef.current = false
            markGuardClean(ONBOARD_DRAFT_GUARD_ID)
            const shouldDeferSubTab = tracker.fromGuard || Boolean(isPromptOpen?.())
            if (shouldDeferSubTab) {
              if (!tracker.fromGuard) {
                const capturedDiscardGen = guardDiscardGenRef.current
                afterPromptClose?.(() => {
                  if (!tracker.cancelledByDiscard && capturedDiscardGen === guardDiscardGenRef.current && mountedRef.current && currentAccessViewRef.current === 'onboard') {
                    setUserSubTabRef.current('existing')
                  }
                })
              }
            } else {
              setUserSubTab('existing')
            }
            setSelectedUserEditMode(false)
            setUserActionMessage(`Onboarded ${user.display_name || user.email || user.subject} with ${initialBindings.length} role ${initialBindings.length === 1 ? 'binding' : 'bindings'}.`)
            setUserActionError('')
            succeeded = true
            await loadCurrentUsers()
          } catch (error: unknown) {
            if (!tracker.cancelledByDiscard && mountedRef.current) {
              const message = getErrorMessage(error, 'Unable to create user')
              if (entra && canManageUserLifecycle && /offboarded/i.test(message) && onboardSubjectRef.current === submittedSubject) setOffboardedConflict(true)
              setUserActionError(message)
              setUserActionMessage('')
            }
          }
        })
      } finally {
        if (inFlightCreateUserRef.current === tracker) {
          inFlightCreateUserRef.current = null
        }
      }
      return succeeded
    })()
    inFlightCreateUserRef.current = tracker
    return tracker.promise
  }

  const updateSelectedUser = async (options?: { fromGuard?: boolean }): Promise<boolean> => {
    const initialUser = selectedUserRef.current ?? selectedUser
    if (
      options?.fromGuard
      && inFlightUpdateUserRef.current
      && !inFlightUpdateUserRef.current.cancelledByDiscard
      && initialUser
      && inFlightUpdateUserRef.current.userID === initialUser.id
    ) {
      return inFlightUpdateUserRef.current.promise
    }
    if (options?.fromGuard && accessMutationInFlightRef.current) {
      if (!(await awaitSettlingMutation(editUserSessionGenRef))) return false
    }
    const targetUser = options?.fromGuard ? selectedUserRef.current : (selectedUserRef.current ?? selectedUser)
    if (
      accessMutationInFlightRef.current
      || !targetUser
      || !canManageUserBindings
      || editingUserIDRef.current !== targetUser.id
      || deletedUserIDsRef.current.has(targetUser.id)
    ) {
      return false
    }
    setEditUserSubmitAttempted(true)
    if (canManageUserLifecycle && !editUserForm.subject.trim()) {
      setUserActionError('Subject is required.')
      setUserActionMessage('')
      document.getElementById(editUserSubjectId)?.focus()
      return false
    }
    if (canManageUserLifecycle && editUserEmailInvalid) {
      setUserActionError('Enter a valid email address before saving the user.')
      setUserActionMessage('')
      document.getElementById(editUserEmailId)?.focus()
      return false
    }
    const entraUser = targetUser.identity_provider === 'entra'
    const entraBaseline = entraUserEditBaselineRef.current
    const bindingDrafts = entra
      ? editBindingDrafts.map(draft => ({ ...draft, scopeID: draft.scopeID.trim() }))
      : editBindingDrafts
    if (entra && entraBaseline?.userID !== targetUser.id) {
      setUserActionError('The user identity changed. Reopen the editor before saving.')
      setUserActionMessage('')
      return false
    }
    if (entra && bindingDrafts.some(draft => !isValidUserBindingDraft(draft))) {
      setUserActionError('Enter a scope ID for each grant or remove the incomplete grant before saving.')
      setUserActionMessage('')
      return false
    }
    const desiredBindings = normalizedUserBindingDrafts(bindingDrafts)
    if (desiredBindings.length === 0 && !entra) {
      setUserActionError('Choose at least one role binding before saving access changes.')
      setUserActionMessage('')
      return false
    }
    const capturedSessionGen = editUserSessionGenRef.current
    const tracker = {
      promise: Promise.resolve(false),
      userID: targetUser.id,
      cancelledByDiscard: false,
    }
    tracker.promise = (async () => {
      let succeeded = false
      const isSuperseded = () => (
        tracker.cancelledByDiscard || !mountedRef.current || editUserSessionGenRef.current !== capturedSessionGen
      )
      try {
        await runAccessMutation(async () => {
          let reconciledUser = targetUser
          let reconciledBindings = [...(targetUser.bindings || [])]
          let committedAnyChange = false
          const publishReconciledUser = () => {
            const snapshot: DashboardUser = { ...targetUser, ...reconciledUser, bindings: reconciledBindings }
            publishAuthoritativeUser(snapshot)
            return snapshot
          }
          try {
            const desiredSignatures = new Set(desiredBindings.map(draftSignature))
            if (entra && entraBaseline) {
              const existingSignatures = new Set(entraBaseline.bindings.map(bindingSignature))
              const addedDrafts = desiredBindings.filter(binding => !existingSignatures.has(draftSignature(binding)))
              const add = addedDrafts.map(binding => ({
                scope_type: binding.scopeType,
                scope_id: binding.scopeType === 'global' ? '' : binding.scopeID,
                role: binding.role,
              }))
              const remove = entraBaseline.bindings.filter(binding => !desiredSignatures.has(bindingSignature(binding))).map(binding => binding.id)
              if (add.length + remove.length > 100) {
                throw new Error('Save up to 100 grant changes at a time.')
              }
              if (add.length || remove.length) {
                const { bindings } = await api.applyEntraUserBindings(targetUser.id, add, remove)
                committedAnyChange = true
                const bindingsByID = new Map(reconciledBindings.map(binding => [binding.id, binding]))
                reconciledBindings = bindings.map(binding => ({
                  user_id: targetUser.id,
                  created_at: '',
                  updated_at: '',
                  ...bindingsByID.get(binding.id),
                  ...binding,
                }))
                // A later profile failure can leave this editor open. Advance
                // its baseline only for explicit changes from this batch.
                if (!isSuperseded()) {
                  const removedIDs = new Set(remove)
                  const addedSignatures = new Set(addedDrafts.map(draftSignature))
                  entraUserEditBaselineRef.current = {
                    ...entraBaseline,
                    bindings: [
                      ...entraBaseline.bindings.filter(binding => !removedIDs.has(binding.id)),
                      ...reconciledBindings.filter(binding => addedSignatures.has(bindingSignature(binding))),
                    ],
                  }
                }
              }
            } else {
              const existingSignatures = new Set(reconciledBindings.map(bindingSignature))
              // Add replacement grants before removing old ones. A failed grant must
              // never strand the user with zero access or a partially deleted role.
              for (const binding of desiredBindings) {
                const signature = draftSignature(binding)
                if (!existingSignatures.has(signature)) {
                  const request = {
                    scope_type: binding.scopeType,
                    scope_id: binding.scopeType === 'global' ? undefined : binding.scopeID,
                    role: binding.role,
                  }
                  const response = await api.createAuthUserBinding(targetUser.id, request) as DashboardUserRoleBinding
                  // Preserve the requested identity even when an older controller
                  // returns an acknowledgement-only response.
                  const created: DashboardUserRoleBinding = {
                    ...response,
                    user_id: response.user_id || targetUser.id,
                    scope_type: response.scope_type || binding.scopeType,
                    scope_id: response.scope_id ?? (binding.scopeType === 'global' ? '' : binding.scopeID),
                    role: response.role || binding.role,
                  }
                  reconciledBindings = [...reconciledBindings, created]
                  existingSignatures.add(signature)
                  committedAnyChange = true
                }
              }
              for (const binding of [...reconciledBindings]) {
                const signature = bindingSignature(binding)
                if (!desiredSignatures.has(signature)) {
                  let bindingID = binding.id
                  if (!bindingID) {
                    const fresh = await api.getAuthUser(targetUser.id)
                    bindingID = fresh?.bindings?.find(candidate => bindingSignature(candidate) === signature)?.id || ''
                  }
                  if (bindingID) {
                    await api.deleteAuthUserBinding(targetUser.id, bindingID)
                  }
                  reconciledBindings = reconciledBindings.filter(candidate =>
                    bindingID ? candidate.id !== bindingID : bindingSignature(candidate) !== signature,
                  )
                  existingSignatures.delete(signature)
                  committedAnyChange = true
                }
              }
            }
            // Commit profile edits only after access reconciliation succeeds, so a
            // binding failure cannot also leave an unrelated partial profile edit.
            if (canManageUserLifecycle) {
              const email = editUserForm.email.trim()
              const displayName = editUserForm.displayName.trim()
              const subject = editUserForm.subject.trim()
              const profile = entra && entraBaseline ? {
                ...(!entraUser && subject !== entraBaseline.profile.subject.trim() ? { subject } : {}),
                ...(email !== entraBaseline.profile.email.trim() ? { email } : {}),
                ...(displayName !== entraBaseline.profile.displayName.trim() ? { display_name: displayName } : {}),
              } : {
                subject,
                email: email || undefined,
                display_name: displayName || undefined,
              }
              if (Object.keys(profile).length) {
                reconciledUser = await api.updateAuthUser(targetUser.id, profile)
                committedAnyChange = true
              }
            }
            const user = publishReconciledUser()
            if (isSuperseded()) {
              await loadCurrentUsers()
              return
            }
            setSelectedUserID(user.id)
            editingUserIDRef.current = ''
            editingUserSnapshotRef.current = null
            entraUserEditBaselineRef.current = null
            selectedUserDraftDirtyRef.current = false
            markGuardClean('access-selected-user-edit-draft')
            setSelectedUserEditMode(false)
            setUserActionMessage(`${canManageUserLifecycle ? 'Updated' : 'Updated access for'} ${user.display_name || user.email || user.subject}.`)
            setUserActionError('')
            succeeded = true
            await loadCurrentUsers()
          } catch (error: unknown) {
            const message = getErrorMessage(error, 'Unable to update user')
            if (committedAnyChange) {
              const reconciled = publishReconciledUser()
              if (!isSuperseded()) {
                editingUserSnapshotRef.current = reconciled
                await loadCurrentUsers()
                if (!isSuperseded()) {
                  setUserActionError(`${message} Some changes were already applied; current access was reconciled before retrying.`)
                }
              } else {
                await loadCurrentUsers()
              }
            } else if (!isSuperseded()) {
              setUserActionError(message)
            }
            if (!isSuperseded()) {
              setUserActionMessage('')
            }
          }
        })
      } finally {
        if (inFlightUpdateUserRef.current === tracker) {
          inFlightUpdateUserRef.current = null
        }
      }
      return succeeded
    })()
    inFlightUpdateUserRef.current = tracker
    return tracker.promise
  }

  const setUserActive = async (user: DashboardUser, active: boolean) => {
    if (!canManageUserLifecycle || accessMutationInFlightRef.current) return
    if (typeof window !== 'undefined' && !(await confirmAction(`${active ? 'Enable' : 'Disable'} access for ${user.display_name || user.subject}?${active ? '' : ' They are signed out and cannot sign in until access is enabled again.'}`, { title: active ? 'Enable user access' : 'Disable user access', confirmLabel: active ? 'Enable access' : 'Disable access', destructive: !active }))) {
      return
    }
    await runAccessMutation(async () => {
      try {
        const updated = await (active ? api.enableAuthUser(user.id) : api.disableAuthUser(user.id))
        publishAuthoritativeUser(updated)
        setUserActionMessage(`${active ? 'Enabled' : 'Disabled'} access for ${user.display_name || user.subject}.`)
        setUserActionError('')
        await loadCurrentUsers()
      } catch (error: unknown) {
        setUserActionError(getErrorMessage(error, `Unable to ${active ? 'enable' : 'disable'} user access`))
        setUserActionMessage('')
      }
    })
  }

  const revokeSessions = async (user: DashboardUser) => {
    if (!canManageUserLifecycle || accessMutationInFlightRef.current) return
    if (typeof window !== 'undefined' && !(await confirmAction(`Sign out all active sessions for ${user.display_name || user.subject}? Their account stays active but they must sign in again.`, { title: 'Sign out all sessions', confirmLabel: 'Sign out sessions', destructive: true }))) {
      return
    }
    await runAccessMutation(async () => {
      try {
        const updated = await api.revokeAuthUserSessions(user.id)
        publishAuthoritativeUser(updated)
        setUserActionMessage(`Revoked active sessions for ${user.display_name || user.subject}.`)
        setUserActionError('')
        await loadCurrentUsers()
      } catch (error: unknown) {
        setUserActionError(getErrorMessage(error, 'Unable to revoke user sessions'))
        setUserActionMessage('')
      }
    })
  }

  const deleteUser = async (user: DashboardUser) => {
    if (!canManageUserLifecycle || accessMutationInFlightRef.current) return
    if (typeof window !== 'undefined' && !(await confirmAction(`Permanently delete ${user.display_name || user.subject} and all of their role bindings? This cannot be undone. To preserve the audit trail, use Disable access instead.`, { title: 'Delete user', confirmLabel: 'Delete user', destructive: true }))) {
      return
    }
    await runAccessMutation(async () => {
      try {
        await api.deleteAuthUser(user.id)
        publishDeletedUser(user.id)
        if (editingUserIDRef.current === user.id || selectedUserRef.current?.id === user.id) {
          invalidateEditSession(editUserSessionGenRef, inFlightUpdateUserRef)
          editingUserIDRef.current = ''
          editingUserSnapshotRef.current = null
          entraUserEditBaselineRef.current = null
          selectedUserDraftDirtyRef.current = false
          markGuardClean('access-selected-user-edit-draft')
          setSelectedUserEditMode(false)
        }
        if (userMatchesCurrentServerFilters(user)) setUsersTotal(total => Math.max(0, total - 1))
        setAllUsersTotal(total => total !== undefined ? Math.max(0, total - 1) : undefined)
        setUserActionMessage(`Deleted ${user.display_name || user.subject}.`)
        setUserActionError('')
        if (selectedUserRef.current?.id === user.id) {
          setSelectedUserID('')
        }
        await loadCurrentUsers()
      } catch (error: unknown) {
        setUserActionError(getErrorMessage(error, 'Unable to delete user'))
        setUserActionMessage('')
      }
    })
  }

  const createAccount = async (options?: { deferIssuedKey?: boolean }): Promise<boolean> => {
    if (options?.deferIssuedKey && inFlightCreateAccountRef.current && !inFlightCreateAccountRef.current.cancelledByDiscard) {
      inFlightCreateAccountRef.current.deferIssuedKey = true
      return inFlightCreateAccountRef.current.promise
    }
    if (options?.deferIssuedKey && accessMutationInFlightRef.current) {
      if (!(await awaitSettlingMutation(guardDiscardGenRef))) return false
    }
    if (accessMutationInFlightRef.current) return false
    setCreateAccountSubmitAttempted(true)
    if (!canManageServiceAccounts) {
      setActionError('Current session cannot manage service-account API keys.')
      setActionMessage('')
      return false
    }
    if (!form.name.trim()) {
      setActionError('Service account name is required.')
      setActionMessage('')
      document.getElementById(createAccountIds.name)?.focus()
      return false
    }
    if (accountContactInvalid) {
      setActionError('Enter a valid contact email before creating the service account.')
      setActionMessage('')
      document.getElementById(createAccountIds.contact)?.focus()
      return false
    }
    if (accountRotationError) {
      setActionError(accountRotationError)
      setActionMessage('')
      document.getElementById(createAccountIds.rotationDays)?.focus()
      return false
    }
    if (form.globalRoles.length === 0) {
      setActionError('Choose at least one global role.')
      setActionMessage('')
      return false
    }
    if (form.scopes.length === 0) {
      setActionError('Choose at least one token scope.')
      setActionMessage('')
      return false
    }
    const preConfirmDiscardGen = guardDiscardGenRef.current
    if (!(await confirmBroadAutomationScope(form.scopes, 'This service account'))) {
      return false
    }
    if (!mountedRef.current || guardDiscardGenRef.current !== preConfirmDiscardGen || accessMutationInFlightRef.current) {
      return false
    }
    const tracker = {
      promise: Promise.resolve(false),
      deferIssuedKey: Boolean(options?.deferIssuedKey),
      cancelledByDiscard: false,
    }
    tracker.promise = (async () => {
      let succeeded = false
      try {
        await runAccessMutation(async () => {
          try {
            const response = await api.createAuthServiceAccount({
              name: form.name.trim(),
              description: form.description.trim() || undefined,
              owner_id: form.owner.trim() || undefined,
              contact_email: form.contact.trim() || undefined,
              global_roles: form.globalRoles,
              project_roles: toProjectRolesPayload(form.projectRoles),
              domain_roles: toProjectRolesPayload(form.domainRoles),
              application_repository_roles: toProjectRolesPayload(form.applicationRepositoryRoles),
              scopes: form.scopes,
              expires_at: parseOptionalDateTime(form.expiresAt),
              rotation_interval_days: rotationDaysValue(form.rotationDays),
            })
            publishAuthoritativeAccount(response.service_account)
            if (tracker.cancelledByDiscard) {
              await loadAccounts()
              return
            }
            const nextIssuedKey: IssuedKeyState = {
              key: response.api_key,
              accountName: response.service_account.name,
              mode: 'created',
            }
            const shouldDeferReveal = tracker.deferIssuedKey || Boolean(isPromptOpen?.())
            // Register the uncopied-key guard before clearing the creation draft or
            // awaiting loadAccounts(), eliminating any gap where navigation can drop the key.
            uncopiedIssuedKeyDirtyRef.current = true
            if (shouldDeferReveal) {
              pendingPostGuardIssuedKeyRef.current = nextIssuedKey
              needsAccountPostSaveFlushRef.current = true
            } else {
              needsAccountPostSaveFlushRef.current = false
              setCopyMessage('')
              if (mountedRef.current) {
                setIssuedKey(nextIssuedKey)
              }
            }
            setSelectedAccountID(response.service_account.id)
            openRightRailDetails()
            // Clear the saved draft before the guarded tab switch (see createUser);
            // otherwise the guard dialog stacks over the one-time API-key dialog.
            const nextBaseline = buildPresetForm(presetByID('ci'), activeProject?.id)
            setAccountCreationBaseline(nextBaseline)
            setForm(nextBaseline)
            setCreateAccountDirty({ name: false, contact: false, rotationDays: false })
            setCreateAccountTouched({ name: false, contact: false, rotationDays: false })
            setCreateAccountSubmitAttempted(false)
            accountCreationDraftDirtyRef.current = false
            markGuardClean(ACCOUNT_CREATION_DRAFT_GUARD_ID)
            if (shouldDeferReveal) {
              if (!tracker.deferIssuedKey) {
                const capturedDiscardGen = guardDiscardGenRef.current
                afterPromptClose?.(() => {
                  if (!tracker.cancelledByDiscard && capturedDiscardGen === guardDiscardGenRef.current) {
                    flushDeferredAccountPostSave()
                  }
                })
              }
            } else {
              setServiceAccountSubTab('existing')
            }
            setActionMessage(`Created ${response.service_account.name}. Copy the issued key before closing the dialog.`)
            setActionError('')
            succeeded = true
            await loadAccounts()
          } catch (error: unknown) {
            if (!tracker.cancelledByDiscard && mountedRef.current) {
              setActionError(getErrorMessage(error, 'Unable to create service account'))
              setActionMessage('')
            }
          }
        })
      } finally {
        if (inFlightCreateAccountRef.current === tracker) {
          inFlightCreateAccountRef.current = null
        }
      }
      return succeeded
    })()
    inFlightCreateAccountRef.current = tracker
    return tracker.promise
  }

  const rotateAccount = async (account: DashboardServiceAccount) => {
    if (!canManageServiceAccounts || accessMutationInFlightRef.current) return
    if (typeof window !== 'undefined' && !(await confirmAction(`Rotate API key for ${account.name}? Existing automation must be updated with the new key.`, { title: 'Rotate API key', confirmLabel: 'Rotate key', destructive: true }))) {
      return
    }
    await runAccessMutation(async () => {
      try {
        const response = await api.rotateAuthServiceAccount(account.id)
        publishAuthoritativeAccount(response.service_account)
        setCopyMessage('')
        setIssuedKey({ key: response.api_key, accountName: response.service_account.name, mode: 'rotated' })
        setSelectedAccountID(response.service_account.id)
        openRightRailDetails()
        setActionMessage(`Rotated API key for ${response.service_account.name}.`)
        setActionError('')
        await loadAccounts()
      } catch (error: unknown) {
        setActionError(getErrorMessage(error, 'Unable to rotate service account key'))
        setActionMessage('')
      }
    })
  }

  const setAccountActive = async (account: DashboardServiceAccount, active: boolean) => {
    if (!canManageServiceAccounts || accessMutationInFlightRef.current) return
    if (typeof window !== 'undefined' && !(await confirmAction(`${active ? 'Enable' : 'Disable'} access for ${account.name}?${active ? '' : ' Its key stops working until access is enabled again.'}`, { title: active ? 'Enable service account access' : 'Disable service account access', confirmLabel: active ? 'Enable access' : 'Disable access', destructive: !active }))) {
      return
    }
    await runAccessMutation(async () => {
      try {
        const updated = await api.updateAuthServiceAccount(account.id, { active }) as DashboardServiceAccount
        publishAuthoritativeAccount(updated)
        setActionMessage(`${active ? 'Enabled' : 'Disabled'} access for ${account.name}.`)
        setActionError('')
        await loadAccounts()
      } catch (error: unknown) {
        setActionError(getErrorMessage(error, `Unable to ${active ? 'enable' : 'disable'} service account`))
        setActionMessage('')
      }
    })
  }

  const deleteAccount = async (account: DashboardServiceAccount) => {
    if (!canManageServiceAccounts || accessMutationInFlightRef.current) return
    if (typeof window !== 'undefined' && !(await confirmAction(`Delete ${account.name}? This cannot be undone.`, { title: 'Delete service account', confirmLabel: 'Delete', destructive: true }))) {
      return
    }
    await runAccessMutation(async () => {
      try {
        await api.deleteAuthServiceAccount(account.id)
        publishDeletedAccount(account.id)
        if (editingAccountIDRef.current === account.id || selectedAccountRef.current?.id === account.id) {
          invalidateEditSession(editAccountSessionGenRef, inFlightUpdateAccountRef)
          editingAccountIDRef.current = ''
          selectedAccountDraftDirtyRef.current = false
          markGuardClean('access-selected-service-account-edit-draft')
          setAccountEditMode(false)
        }
        setActionMessage(`Deleted ${account.name}.`)
        setActionError('')
        await loadAccounts()
      } catch (error: unknown) {
        setActionError(getErrorMessage(error, 'Unable to delete service account'))
        setActionMessage('')
      }
    })
  }

  const editAccount = (account: DashboardServiceAccount) => {
    if (!canManageServiceAccounts) return
    if (accountEditMode && selectedAccountID === account.id) {
      setAccountEditorFocusRequest(value => value + 1)
      return
    }
    runGuarded(() => {
      invalidateEditSession(editAccountSessionGenRef, inFlightUpdateAccountRef)
      editingAccountIDRef.current = account.id
      setSelectedAccountID(account.id)
      setEditAccountForm(formFromServiceAccount(account))
      setEditAccountDirty({ name: false, contact: false, rotationDays: false })
      setEditAccountTouched({ name: false, contact: false, rotationDays: false })
      setEditAccountSubmitAttempted(false)
      setAccountEditMode(true)
      setAccountEditorFocusRequest(value => value + 1)
      setActionError('')
      setActionMessage('')
    })
  }

  const cancelEditAccount = () => {
    invalidateEditSession(editAccountSessionGenRef, inFlightUpdateAccountRef)
    editingAccountIDRef.current = ''
    selectedAccountDraftDirtyRef.current = false
    setAccountEditMode(false)
    setEditAccountDirty({ name: false, contact: false, rotationDays: false })
    setEditAccountTouched({ name: false, contact: false, rotationDays: false })
    setEditAccountSubmitAttempted(false)
    setActionError('')
  }

  const updateAccount = async (account: DashboardServiceAccount, options?: { fromGuard?: boolean }): Promise<boolean> => {
    if (
      options?.fromGuard
      && inFlightUpdateAccountRef.current
      && !inFlightUpdateAccountRef.current.cancelledByDiscard
      && inFlightUpdateAccountRef.current.accountID === account.id
    ) {
      return inFlightUpdateAccountRef.current.promise
    }
    if (options?.fromGuard && accessMutationInFlightRef.current) {
      if (!(await awaitSettlingMutation(editAccountSessionGenRef))) return false
    }
    const targetAccount = options?.fromGuard ? selectedAccountRef.current : account
    if (
      !targetAccount
      || !canManageServiceAccounts
      || accessMutationInFlightRef.current
      || editingAccountIDRef.current !== targetAccount.id
      || deletedAccountIDsRef.current.has(targetAccount.id)
    ) {
      return false
    }
    setEditAccountSubmitAttempted(true)
    if (!editAccountForm.name.trim()) {
      setActionError('Service account name is required.')
      document.getElementById(editAccountIds.name)?.focus()
      return false
    }
    if (editAccountContactInvalid) {
      setActionError('Enter a valid contact email before saving the service account.')
      document.getElementById(editAccountIds.contact)?.focus()
      return false
    }
    if (editAccountRotationError) {
      setActionError(editAccountRotationError)
      document.getElementById(editAccountIds.rotationDays)?.focus()
      return false
    }
    // The backend rejects empty role/scope sets on a PATCH (disable a key with the
    // Disable action instead of stripping its permissions).
    if (editAccountForm.globalRoles.length === 0) {
      setActionError('Keep at least one global role (use Disable access to deactivate the key).')
      return false
    }
    if (editAccountForm.scopes.length === 0) {
      setActionError('Keep at least one token scope (use Disable access to deactivate the key).')
      return false
    }
    const preConfirmSessionGen = editAccountSessionGenRef.current
    if (!(await confirmBroadAutomationScope(editAccountForm.scopes, targetAccount.name))) {
      return false
    }
    if (
      !mountedRef.current
      || editAccountSessionGenRef.current !== preConfirmSessionGen
      || editingAccountIDRef.current !== targetAccount.id
      || accessMutationInFlightRef.current
    ) {
      return false
    }
    const tracker = {
      promise: Promise.resolve(false),
      accountID: targetAccount.id,
      cancelledByDiscard: false,
    }
    tracker.promise = (async () => {
      let succeeded = false
      const isSuperseded = () => (
        tracker.cancelledByDiscard || !mountedRef.current || editAccountSessionGenRef.current !== preConfirmSessionGen
      )
      try {
        await runAccessMutation(async () => {
          try {
            const updated = await api.updateAuthServiceAccount(targetAccount.id, {
              name: editAccountForm.name.trim(),
              description: editAccountForm.description.trim(),
              owner_id: editAccountForm.owner.trim(),
              contact_email: editAccountForm.contact.trim(),
              global_roles: editAccountForm.globalRoles,
              project_roles: mergeScopedRolesPayload(editAccountForm.projectRoles, targetAccount.project_roles),
              domain_roles: mergeScopedRolesPayload(editAccountForm.domainRoles, targetAccount.domain_roles),
              application_repository_roles: mergeScopedRolesPayload(editAccountForm.applicationRepositoryRoles, targetAccount.application_repository_roles),
              scopes: editAccountForm.scopes,
              expires_at: parseOptionalDateTime(editAccountForm.expiresAt) ?? '',
              rotation_interval_days: rotationDaysValue(editAccountForm.rotationDays, { allowZero: true }),
            }) as DashboardServiceAccount
            publishAuthoritativeAccount(updated)
            if (isSuperseded()) {
              await loadAccounts()
              return
            }
            editingAccountIDRef.current = ''
            selectedAccountDraftDirtyRef.current = false
            markGuardClean('access-selected-service-account-edit-draft')
            setAccountEditMode(false)
            setEditAccountDirty({ name: false, contact: false, rotationDays: false })
            setEditAccountTouched({ name: false, contact: false, rotationDays: false })
            setEditAccountSubmitAttempted(false)
            setActionMessage(`Updated ${editAccountForm.name.trim()}.`)
            setActionError('')
            succeeded = true
            await loadAccounts()
          } catch (error: unknown) {
            if (!isSuperseded()) {
              setActionError(getErrorMessage(error, 'Unable to update service account'))
              setActionMessage('')
            }
          }
        })
      } finally {
        if (inFlightUpdateAccountRef.current === tracker) {
          inFlightUpdateAccountRef.current = null
        }
      }
      return succeeded
    })()
    inFlightUpdateAccountRef.current = tracker
    return tracker.promise
  }

  const addBindingDraft = (setter: Dispatch<SetStateAction<UserBindingForm[]>>, scopeType: DashboardUserRoleScopeType) => {
    setter(prev => [...prev, createUserBindingDraft(scopeType, projects, domains, activeProject, activeDomain, applicationRepository)])
  }

  const updateBindingDraft = (setter: Dispatch<SetStateAction<UserBindingForm[]>>, draftID: string, updates: Partial<UserBindingForm>) => {
    setter(prev => prev.map(draft => {
      if (draft.id !== draftID) return draft
      if (updates.scopeType && updates.scopeType !== draft.scopeType) {
        return {
          ...draft,
          ...updates,
          scopeID: defaultScopeID(updates.scopeType, projects, domains, activeProject, activeDomain, applicationRepository),
          role: roleOptionsForScope(updates.scopeType)[0]?.id || draft.role,
        }
      }
      return { ...draft, ...updates }
    }))
  }

  const removeBindingDraft = (setter: Dispatch<SetStateAction<UserBindingForm[]>>, draftID: string) => {
    setter(prev => prev.filter(draft => draft.id !== draftID))
  }

  const resetSelectedUserEditDrafts = () => {
    if (!selectedUser) return
    setEditUserForm({
      subject: selectedUser.subject || '',
      email: selectedUser.email || '',
      displayName: selectedUser.display_name || '',
    })
    setEditBindingDrafts((selectedUser.bindings || []).map(userBindingDraftFromBinding))
  }

  const cancelSelectedUserEdit = () => {
    invalidateEditSession(editUserSessionGenRef, inFlightUpdateUserRef)
    resetSelectedUserEditDrafts()
    setEditUserDirty({ subject: false, email: false })
    setEditUserTouched({ subject: false, email: false })
    setEditUserSubmitAttempted(false)
    setUserActionError('')
    editingUserIDRef.current = ''
    editingUserSnapshotRef.current = null
    entraUserEditBaselineRef.current = null
    selectedUserDraftDirtyRef.current = false
    setSelectedUserEditMode(false)
  }

  const resetOnboardDrafts = () => {
    const bindings = initialUserBindingDrafts(projects, domains, activeProject, activeDomain, applicationRepository)
    onboardSeededTierRef.current = onboardScopeTier
    setOnboardBaselineSignature(userDraftSignature(EMPTY_USER_FORM, bindings))
    setUserForm(EMPTY_USER_FORM)
    setOnboardDirty({ subject: false, email: false })
    setOnboardTouched({ subject: false, email: false })
    setOnboardSubmitAttempted(false)
    setOnboardBindingDrafts(bindings)
    setOffboardedConflict(false)
    setRestoreOffboarded(false)
    setUserActionError('')
  }

  const resetAccountCreationDraft = () => {
    const nextBaseline = buildPresetForm(presetByID('ci'), activeProject?.id)
    setAccountCreationBaseline(nextBaseline)
    setForm(nextBaseline)
    setCreateAccountDirty({ name: false, contact: false, rotationDays: false })
    setCreateAccountTouched({ name: false, contact: false, rotationDays: false })
    setCreateAccountSubmitAttempted(false)
    setActionError('')
  }

  const selectUser = (user: DashboardUser) => {
    runGuarded(() => {
      invalidateEditSession(editUserSessionGenRef, inFlightUpdateUserRef)
      setUserInspectorFocusRequest(value => value + 1)
      editingUserIDRef.current = ''
      editingUserSnapshotRef.current = null
      entraUserEditBaselineRef.current = null
      setSelectedUserID(user.id)
      openRightRailDetails()
      setSelectedUserEditMode(false)
    })
  }

  const editUser = (user: DashboardUser) => {
    if (!canManageUserBindings) return
    if (selectedUserEditMode && selectedUserID === user.id) {
      setUserEditorFocusRequest(value => value + 1)
      return
    }
    runGuarded(() => {
      invalidateEditSession(editUserSessionGenRef, inFlightUpdateUserRef)
      setUserEditorFocusRequest(value => value + 1)
      editingUserIDRef.current = user.id
      editingUserSnapshotRef.current = user
      // Keep the profile and grants shown when the editor opened.
      entraUserEditBaselineRef.current = entra
        ? { userID: user.id, bindings: [...(user.bindings || [])], profile: userEditProfile(user) }
        : null
      setSelectedUserID(user.id)
      openRightRailDetails()
      setSelectedUserEditMode(true)
      seedEditUserForm(user)
      setUserActionError('')
      setUserActionMessage('')
    })
  }

  const selectAccount = (account: DashboardServiceAccount) => {
    if (!accountEditMode && selectedAccountID === account.id) {
      openRightRailDetails()
      return
    }
    runGuarded(() => {
      invalidateEditSession(editAccountSessionGenRef, inFlightUpdateAccountRef)
      editingAccountIDRef.current = ''
      setSelectedAccountID(account.id)
      openRightRailDetails()
      setAccountEditMode(false)
    })
  }

  const onboardDraftDirty = userSubTab === 'onboard'
    && userDraftSignature(userForm, onboardBindingDrafts) !== onboardBaselineSignature
  const entraEditBaseline = entra && selectedUser && entraUserEditBaselineRef.current?.userID === selectedUser.id
    ? entraUserEditBaselineRef.current
    : null
  const selectedUserDraftDirty = Boolean(
    selectedUserEditMode
    && selectedUser
    && userDraftSignature(editUserForm, editBindingDrafts) !== userDraftSignature(
      entraEditBaseline?.profile ?? userEditProfile(selectedUser),
      (entraEditBaseline?.bindings ?? selectedUser.bindings ?? []).map(userBindingDraftFromBinding),
    ),
  )
  const accountCreationDraftDirty = serviceAccountSubTab === 'generate'
    && serviceAccountDraftSignature(form) !== serviceAccountDraftSignature(accountCreationBaseline)
  const selectedAccountDraftDirty = Boolean(
    accountEditMode
    && selectedAccount
    && serviceAccountDraftSignature(editAccountForm) !== serviceAccountDraftSignature(formFromServiceAccount(selectedAccount)),
  )

  const onboardDraftDirtyRef = useRef(onboardDraftDirty)
  onboardDraftDirtyRef.current = onboardDraftDirty
  const createUserRef = useRef(createUser)
  createUserRef.current = createUser
  const resetOnboardDraftsRef = useRef(resetOnboardDrafts)
  resetOnboardDraftsRef.current = resetOnboardDrafts
  const onboardNavigationGuard = useMemo<NavigationGuard>(() => ({
    id: ONBOARD_DRAFT_GUARD_ID,
    label: 'User onboarding form',
    isDirty: () => onboardDraftDirtyRef.current,
    save: () => createUserRef.current({ fromGuard: true }),
    afterSave: () => {
      if (mountedRef.current && currentAccessViewRef.current === 'onboard') {
        setUserSubTabRef.current('existing')
      }
    },
    discard: () => {
      guardDiscardGenRef.current += 1
      if (inFlightCreateUserRef.current) {
        inFlightCreateUserRef.current.cancelledByDiscard = true
        inFlightCreateUserRef.current = null
      }
      resetOnboardDraftsRef.current()
    },
  }), [])
  useNavigationGuard(canManageUserLifecycle ? onboardNavigationGuard : null, onboardDraftDirty)

  selectedUserDraftDirtyRef.current = selectedUserDraftDirty
  const updateSelectedUserRef = useRef(updateSelectedUser)
  updateSelectedUserRef.current = updateSelectedUser
  const discardSelectedUserDraftRef = useRef<() => void>(() => undefined)
  discardSelectedUserDraftRef.current = cancelSelectedUserEdit
  const selectedUserNavigationGuard = useMemo<NavigationGuard>(() => ({
    id: 'access-selected-user-edit-draft',
    label: 'User editor',
    isDirty: () => Boolean(editingUserIDRef.current) && selectedUserDraftDirtyRef.current,
    save: () => updateSelectedUserRef.current({ fromGuard: true }),
    discard: () => discardSelectedUserDraftRef.current(),
  }), [])
  useNavigationGuard(selectedUser ? selectedUserNavigationGuard : null, selectedUserDraftDirty)

  const accountCreationDraftDirtyRef = useRef(accountCreationDraftDirty)
  accountCreationDraftDirtyRef.current = accountCreationDraftDirty
  const createAccountRef = useRef(createAccount)
  createAccountRef.current = createAccount
  const resetAccountCreationDraftRef = useRef(resetAccountCreationDraft)
  resetAccountCreationDraftRef.current = resetAccountCreationDraft
  const accountCreationNavigationGuard = useMemo<NavigationGuard>(() => ({
    id: ACCOUNT_CREATION_DRAFT_GUARD_ID,
    label: 'Service-account creation form',
    postSaveGuardId: UNCOPIED_ISSUED_KEY_GUARD_ID,
    hasPendingPostSave: () => Boolean(pendingPostGuardIssuedKeyRef.current),
    isDirty: () => accountCreationDraftDirtyRef.current,
    save: () => createAccountRef.current({ deferIssuedKey: true }),
    afterSave: flushDeferredAccountPostSave,
    discard: () => {
      guardDiscardGenRef.current += 1
      if (inFlightCreateAccountRef.current) {
        inFlightCreateAccountRef.current.cancelledByDiscard = true
        inFlightCreateAccountRef.current = null
      }
      needsAccountPostSaveFlushRef.current = false
      pendingPostGuardIssuedKeyRef.current = null
      uncopiedIssuedKeyDirtyRef.current = false
      markGuardClean(UNCOPIED_ISSUED_KEY_GUARD_ID)
      resetAccountCreationDraftRef.current()
    },
  }), [flushDeferredAccountPostSave, markGuardClean])
  useNavigationGuard(canManageServiceAccounts ? accountCreationNavigationGuard : null, accountCreationDraftDirty)

  selectedAccountDraftDirtyRef.current = selectedAccountDraftDirty
  const updateAccountRef = useRef(updateAccount)
  updateAccountRef.current = updateAccount
  const discardSelectedAccountDraftRef = useRef<() => void>(() => undefined)
  discardSelectedAccountDraftRef.current = () => cancelEditAccount()
  const selectedAccountNavigationGuard = useMemo<NavigationGuard>(() => ({
    id: 'access-selected-service-account-edit-draft',
    label: 'Service-account editor',
    isDirty: () => Boolean(editingAccountIDRef.current) && selectedAccountDraftDirtyRef.current,
    save: () => {
      const account = selectedAccountRef.current
      return account ? updateAccountRef.current(account, { fromGuard: true }) : false
    },
    discard: () => discardSelectedAccountDraftRef.current(),
  }), [])
  useNavigationGuard(selectedAccount ? selectedAccountNavigationGuard : null, selectedAccountDraftDirty)

  const uncopiedIssuedKeyDirty = Boolean((issuedKey && copyMessage !== 'Copied') || pendingPostGuardIssuedKeyRef.current)
  const uncopiedIssuedKeyDirtyRef = useRef(uncopiedIssuedKeyDirty)
  uncopiedIssuedKeyDirtyRef.current = uncopiedIssuedKeyDirty
  const uncopiedIssuedKeyNavigationGuard = useMemo<NavigationGuard>(() => ({
    id: UNCOPIED_ISSUED_KEY_GUARD_ID,
    label: 'Issued API key',
    canSave: false,
    description: 'This one-time API key has not been copied yet. Leaving this page permanently discards the plaintext key.',
    isDirty: () => uncopiedIssuedKeyDirtyRef.current,
    save: () => false,
    discard: () => {
      needsAccountPostSaveFlushRef.current = false
      pendingPostGuardIssuedKeyRef.current = null
      uncopiedIssuedKeyDirtyRef.current = false
      markGuardClean(UNCOPIED_ISSUED_KEY_GUARD_ID)
      setIssuedKey(null)
      setCopyMessage('')
    },
  }), [markGuardClean])
  useNavigationGuard(uncopiedIssuedKeyNavigationGuard, uncopiedIssuedKeyDirty)

  const effectiveAccessCounts = useMemo<AccessNavigationCounts>(() => ({
    users: canUseUsers ? (allUsersTotal ?? summaryCounts?.users) : undefined,
    accounts: canManageServiceAccounts ? (accountsLoaded ? accounts.length : summaryCounts?.accounts) : undefined,
    reviewAttention: canManageUserLifecycle ? (accessReview ? accessReviewAttention?.total : summaryCounts?.reviewAttention) : undefined,
  }), [
    accessReview,
    accessReviewAttention?.total,
    accounts.length,
    accountsLoaded,
    allUsersTotal,
    canManageServiceAccounts,
    canManageUserLifecycle,
    canUseUsers,
    summaryCounts?.accounts,
    summaryCounts?.reviewAttention,
    summaryCounts?.users,
  ])

  useEffect(() => {
    onCountsChange?.(effectiveAccessCounts)
  }, [effectiveAccessCounts, onCountsChange])

  const activeDirtyDraft = useMemo(() => {
    if (activeTab === 'users' && userSubTab === 'onboard' && canManageUserLifecycle && onboardDraftDirty) {
      return {
        canSave: !accessMutationBusy,
        save: () => { void createUserRef.current() },
        discard: () => { resetOnboardDraftsRef.current() },
      }
    }
    if (activeTab === 'users' && userSubTab === 'existing' && selectedUserEditMode && selectedUser && selectedUserDraftDirty) {
      return {
        canSave: !accessMutationBusy && canManageUserBindings,
        save: () => { void updateSelectedUserRef.current() },
        discard: () => { discardSelectedUserDraftRef.current() },
      }
    }
    if (activeTab === 'service_accounts' && serviceAccountSubTab === 'generate' && canManageServiceAccounts && accountCreationDraftDirty) {
      return {
        canSave: !accessMutationBusy,
        save: () => { void createAccountRef.current() },
        discard: () => { resetAccountCreationDraftRef.current() },
      }
    }
    if (activeTab === 'service_accounts' && serviceAccountSubTab === 'existing' && accountEditMode && selectedAccount && selectedAccountDraftDirty) {
      return {
        canSave: !accessMutationBusy && canManageServiceAccounts,
        save: () => {
          const account = selectedAccountRef.current
          if (account) void updateAccountRef.current(account)
        },
        discard: () => { discardSelectedAccountDraftRef.current() },
      }
    }
    return null
  }, [
    accessMutationBusy,
    accountCreationDraftDirty,
    accountEditMode,
    activeTab,
    canManageServiceAccounts,
    canManageUserBindings,
    canManageUserLifecycle,
    onboardDraftDirty,
    selectedAccount,
    selectedAccountDraftDirty,
    selectedUser,
    selectedUserDraftDirty,
    selectedUserEditMode,
    serviceAccountSubTab,
    userSubTab,
  ])

  const accessScopeLabel = activeTab === 'activity'
    ? 'Deployment & scoped audit'
    : 'Global, domain & project roles'

  const accessTopbarContribution = useMemo(() => ({
    id: 'access-page',
    title: 'Access',
    controls: (
      <>
        <span className="ux-save-status settings-scope-status">Applies to: {accessScopeLabel}</span>
        {!activeDirtyDraft && <span className="ux-save-status" role="status">No pending changes</span>}
      </>
    ),
    primaryActions: [
      {
        id: 'save-access-draft',
        hidden: !activeDirtyDraft,
        label: 'Save pending changes',
        compactLabel: 'Save pending',
        onClick: () => { activeDirtyDraft?.save() },
        disabled: !activeDirtyDraft?.canSave,
        tone: 'primary' as const,
      },
    ],
    secondaryActions: [
      {
        id: 'discard-access-draft',
        hidden: !activeDirtyDraft,
        label: 'Discard',
        compactLabel: 'Discard',
        onClick: () => { activeDirtyDraft?.discard() },
        disabled: accessMutationBusy,
        tone: 'secondary' as const,
      },
    ],
    priority: 10,
  }), [accessMutationBusy, accessScopeLabel, activeDirtyDraft])

  useTopbarContribution(accessTopbarContribution)

  useEffect(() => {
    setSelectedFieldTarget(prev => (
      prev?.key.startsWith('access.users.')
      && prev.key !== 'access.users.filters'
      && prev.key !== 'access.users.columns'
        ? null
        : prev
    ))
  }, [selectedUserEditMode, selectedUserID, userSubTab])

  useEffect(() => {
    setSelectedFieldTarget(prev => (
      prev?.key.startsWith('access.accounts.')
      && prev.key !== 'access.accounts.filters'
        ? null
        : prev
    ))
  }, [accountEditMode, selectedAccountID, serviceAccountSubTab])

  const handleJumpToAccessEntry = useCallback((entry: ConfiguredSettingEntry) => {
    if (isAccessWorkspaceView(entry.destinationId)) {
      const targetView = entry.destinationId
      const nextField: SelectedSettingTarget = { key: entry.key, rowIndex: entry.rowIndex }
      runGuarded(() => {
        if (targetView !== currentAccessView) {
          pendingJumpFieldTargetRef.current = nextField
          setAccessView(targetView)
        } else {
          setSelectedFieldTarget(nextField)
        }
        if (entry.domSelector) {
          requestAnimationFrame(() => {
            const el = accessMainRef.current?.querySelector<HTMLElement>(entry.domSelector!)
            el?.focus?.({ preventScroll: true })
            el?.scrollIntoView?.({ block: 'nearest' })
          })
        }
      })
      return
    }
    if (onDestinationChangeRef.current) {
      runNavigationGuarded(() => {
        onDestinationChangeRef.current?.(entry.destinationId, `field-jump:${entry.key}`)
      })
    }
  }, [accessMainRef, currentAccessView, runGuarded, runNavigationGuarded, setAccessView])

  const hasDetailsTab = currentAccessView === 'users' || currentAccessView === 'accounts' || currentAccessView === 'events'
  const accessPersistenceText = (
    currentAccessView === 'onboard'
    || currentAccessView === 'create-account'
    || selectedUserEditMode
    || accountEditMode
  )
    ? 'Guarded draft until saved'
    : 'Saved immediately per action'
  const accessRoleText = canManageSystem
    ? 'Editable (system admin)'
    : canManageUserBindings
      ? 'Editable (scoped admin)'
      : canViewUserActivity
        ? 'Read-only audit viewer'
        : 'Restricted'

  const userDraftForRail = useMemo(() => {
    if (activeTab !== 'users') return undefined
    if (userSubTab === 'onboard') {
      return {
        mode: 'onboard' as const,
        subject: userForm.subject,
        email: userForm.email,
        displayName: userForm.displayName,
        bindingCount: normalizedUserBindingDrafts(onboardBindingDrafts).length,
        dirty: onboardDraftDirty,
      }
    }
    if (selectedUserEditMode && selectedUser) {
      return {
        mode: 'edit' as const,
        subject: editUserForm.subject,
        email: editUserForm.email,
        displayName: editUserForm.displayName,
        bindingCount: normalizedUserBindingDrafts(editBindingDrafts).length,
        active: selectedUser.active,
        dirty: selectedUserDraftDirty,
        savedSubject: selectedUser.subject,
        savedEmail: selectedUser.email || '',
        savedDisplayName: selectedUser.display_name || '',
        savedBindingCount: (selectedUser.bindings || []).length,
        savedActive: selectedUser.active,
      }
    }
    return undefined
  }, [
    activeTab,
    editBindingDrafts,
    editUserForm.displayName,
    editUserForm.email,
    editUserForm.subject,
    onboardBindingDrafts,
    onboardDraftDirty,
    selectedUser,
    selectedUserDraftDirty,
    selectedUserEditMode,
    userForm.displayName,
    userForm.email,
    userForm.subject,
    userSubTab,
  ])

  const accountDraftForRail = useMemo(() => {
    if (activeTab !== 'service_accounts') return undefined
    const countScoped = (candidate: ServiceAccountForm) => (
      Object.values(candidate.projectRoles).filter(Boolean).length
      + Object.values(candidate.domainRoles).filter(Boolean).length
      + Object.values(candidate.applicationRepositoryRoles).filter(Boolean).length
    )
    if (serviceAccountSubTab === 'generate') {
      const baselineForm = accountCreationBaseline
      return {
        mode: 'create' as const,
        purpose: form.purpose,
        name: form.name,
        description: form.description,
        owner: form.owner,
        contact: form.contact,
        scopeCount: form.scopes.length,
        globalRoleCount: form.globalRoles.length,
        scopedRoleCount: countScoped(form),
        expiresAt: form.expiresAt,
        rotationDays: form.rotationDays,
        dirty: accountCreationDraftDirty,
        savedName: baselineForm.name,
        savedDescription: baselineForm.description,
        savedOwner: baselineForm.owner,
        savedContact: baselineForm.contact,
        savedScopeCount: baselineForm.scopes.length,
        savedGlobalRoleCount: baselineForm.globalRoles.length,
        savedScopedRoleCount: countScoped(baselineForm),
        savedExpiresAt: baselineForm.expiresAt,
        savedRotationDays: baselineForm.rotationDays,
      }
    }
    if (accountEditMode && selectedAccount) {
      const savedForm = formFromServiceAccount(selectedAccount)
      return {
        mode: 'edit' as const,
        name: editAccountForm.name,
        description: editAccountForm.description,
        owner: editAccountForm.owner,
        contact: editAccountForm.contact,
        scopeCount: editAccountForm.scopes.length,
        globalRoleCount: editAccountForm.globalRoles.length,
        scopedRoleCount: countScoped(editAccountForm),
        expiresAt: editAccountForm.expiresAt,
        rotationDays: editAccountForm.rotationDays,
        dirty: selectedAccountDraftDirty,
        savedName: savedForm.name,
        savedDescription: savedForm.description,
        savedOwner: savedForm.owner,
        savedContact: savedForm.contact,
        savedScopeCount: savedForm.scopes.length,
        savedGlobalRoleCount: savedForm.globalRoles.length,
        savedScopedRoleCount: countScoped(savedForm),
        savedExpiresAt: savedForm.expiresAt,
        savedRotationDays: savedForm.rotationDays,
      }
    }
    return undefined
  }, [
    accountCreationBaseline,
    accountCreationDraftDirty,
    accountEditMode,
    activeTab,
    editAccountForm,
    form,
    selectedAccount,
    selectedAccountDraftDirty,
    serviceAccountSubTab,
  ])

  const renderUserBindingDraftEditor = (drafts: UserBindingForm[], setter: Dispatch<SetStateAction<UserBindingForm[]>>, limitRows = true) => entra ? (
    <EntraGrantEditor grants={drafts.map(draft => ({ scope_type: draft.scopeType, scope_id: draft.scopeID, role: draft.role }))}
      onChange={grants => setter(grants.map((grant, index) => ({
        id: drafts[index]?.id ?? crypto.randomUUID(),
        scopeType: grant.scope_type,
        scopeID: grant.scope_id,
        role: grant.role,
      })))} projects={projects} domains={domains} repository={applicationRepository} allowGlobal={canManageUserLifecycle} limitRows={limitRows} />
  ) : (
    <div className="access-binding-editor" data-setting-field="access.users.bindings">
      <div className="access-binding-draft-list">
        {drafts.length > 0 ? drafts.map((draft, index) => (
          <div className="access-binding-draft-row" key={draft.id}>
            <div className="access-binding-draft-heading">
              <strong>Binding {index + 1}</strong>
              <button className="btn btn-ghost btn-sm access-danger-action" type="button" onClick={() => removeBindingDraft(setter, draft.id)}>
                Remove
              </button>
            </div>
            <div className="access-binding-draft-grid">
              <label>
                <span>Scope</span>
                <select value={draft.scopeType} onChange={event => updateBindingDraft(setter, draft.id, { scopeType: event.target.value as DashboardUserRoleScopeType })}>
                  {canManageUserLifecycle && <option value="global">Global</option>}
                  <option value="domain">Domain</option>
                  <option value="project">Project</option>
                  {applicationRepository && <option value="application_repository">Repository</option>}
                </select>
              </label>
              {draft.scopeType === 'domain' && (
                <label>
                  <span>Domain</span>
                  <select value={draft.scopeID} onChange={event => updateBindingDraft(setter, draft.id, { scopeID: event.target.value })}>
                    {domains.map(domain => <option key={domain.id} value={domain.id}>{domain.name}</option>)}
                    {domains.length === 0 && activeDomain && <option value={activeDomain.id}>{activeDomain.name}</option>}
                  </select>
                </label>
              )}
              {draft.scopeType === 'project' && (
                <label>
                  <span>Project</span>
                  <select value={draft.scopeID} onChange={event => updateBindingDraft(setter, draft.id, { scopeID: event.target.value })}>
                    {projects.map(project => <option key={project.id} value={project.id}>{project.name}</option>)}
                  </select>
                </label>
              )}
              {draft.scopeType === 'application_repository' && applicationRepository && (
                <label>
                  <span>Repository</span>
                  <select value={draft.scopeID} onChange={event => updateBindingDraft(setter, draft.id, { scopeID: event.target.value })}>
                    <option value={applicationRepository.id}>{applicationRepository.name}</option>
                  </select>
                </label>
              )}
              <label>
                <span>Role</span>
                <select value={draft.role} onChange={event => updateBindingDraft(setter, draft.id, { role: event.target.value })}>
                  {roleOptionsForScope(draft.scopeType).map(option => <option key={option.id} value={option.id}>{option.label}</option>)}
                </select>
              </label>
            </div>
          </div>
        )) : (
          <EmptyState compact title="No role bindings selected." hint="Add a global, domain, or project binding before saving." />
        )}
      </div>
      <div className="access-form-actions access-binding-add-actions">
        {canManageUserLifecycle && (
          <button className="btn btn-secondary btn-sm" type="button" onClick={() => addBindingDraft(setter, 'global')}>Add global role</button>
        )}
        <button className="btn btn-secondary btn-sm" type="button" onClick={() => addBindingDraft(setter, 'domain')} disabled={domains.length === 0 && !activeDomain}>Add domain</button>
        <button className="btn btn-secondary btn-sm" type="button" onClick={() => addBindingDraft(setter, 'project')} disabled={projects.length === 0}>Add project</button>
        <button className="btn btn-secondary btn-sm" type="button" onClick={() => addBindingDraft(setter, 'application_repository')} disabled={!applicationRepository}>Add repository</button>
      </div>
    </div>
  )

  const renderUserLifecycleButtons = (user: DashboardUser) => (
    <>
      <button className="btn btn-secondary btn-sm" type="button" onClick={() => setUserActive(user, !user.active)} disabled={accessMutationBusy || !canManageUserLifecycle}>
        {user.active ? 'Disable access' : 'Enable access'}
      </button>
      <button className="btn btn-secondary btn-sm" type="button" onClick={() => revokeSessions(user)} disabled={accessMutationBusy || !canManageUserLifecycle} title="Sign the user out of all active sessions without disabling the account">
        Revoke sessions
      </button>
      <button className="btn btn-danger btn-sm" type="button" onClick={() => deleteUser(user)} disabled={accessMutationBusy || !canManageUserLifecycle} title="Permanently delete the user and their role bindings (prefer Disable access to keep the audit trail)">
        Delete user
      </button>
    </>
  )

  const renderUserManagementPanel = () => {
    if (!selectedUser || !selectedUserEditMode) return null
    return (
      <form
        className="access-user-management access-control-editor"
        id="access-user-editor"
        noValidate
        onSubmit={event => {
          event.preventDefault()
          void updateSelectedUser()
        }}
      >
        <div className="access-control-section">
          <div className="access-section-heading">
            <div>
              <h4 ref={userEditorHeadingRef} tabIndex={-1}>Edit user</h4>
              <p>Profile updates and access changes apply to {selectedUser.display_name || selectedUser.email || selectedUser.subject}.</p>
            </div>
            <span className={`access-status-badge ${userStatusBadge(selectedUser).tone}`}>{userStatusBadge(selectedUser).label}</span>
          </div>
          <div className="access-form-grid">
            <FormField label="Subject" htmlFor={editUserSubjectId} dataSettingField="access.users.subject" error={showEditUserSubjectError ? 'Subject is required.' : undefined}>
              <input
                value={editUserForm.subject}
                onChange={event => {
                  setEditUserDirty(prev => ({ ...prev, subject: true }))
                  setEditUserForm(prev => ({ ...prev, subject: event.target.value }))
                }}
                onBlur={event => {
                  if (editUserDirty.subject || event.currentTarget.value.trim()) {
                    setEditUserTouched(prev => ({ ...prev, subject: true }))
                  }
                }}
                disabled={!canManageUserLifecycle || selectedUser.identity_provider === 'entra'}
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                aria-invalid={showEditUserSubjectError ? 'true' : 'false'}
              />
            </FormField>
            <FormField label="Email" htmlFor={editUserEmailId} dataSettingField="access.users.email" error={showEditUserEmailError ? 'Enter a valid email address.' : undefined}>
              <input
                type="email"
                autoComplete="email"
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                value={editUserForm.email}
                onChange={event => {
                  setEditUserDirty(prev => ({ ...prev, email: true }))
                  setEditUserForm(prev => ({ ...prev, email: event.target.value }))
                }}
                onBlur={event => {
                  if (editUserDirty.email || event.currentTarget.value.trim()) {
                    setEditUserTouched(prev => ({ ...prev, email: true }))
                  }
                }}
                disabled={!canManageUserLifecycle}
                aria-invalid={showEditUserEmailError ? 'true' : 'false'}
              />
            </FormField>
            <FormField label="Display name" htmlFor={editUserDisplayNameId} dataSettingField="access.users.display_name">
              <input
                autoComplete="name"
                value={editUserForm.displayName}
                onChange={event => setEditUserForm(prev => ({ ...prev, displayName: event.target.value }))}
                disabled={!canManageUserLifecycle}
              />
            </FormField>
          </div>
          <div className="access-account-actions">
            <button className="btn btn-primary btn-sm" type="submit" disabled={accessMutationBusy || !canManageUserBindings}>Save changes</button>
            <button className="btn btn-secondary btn-sm" type="button" onClick={cancelSelectedUserEdit} disabled={accessMutationBusy}>Cancel</button>
            {renderUserLifecycleButtons(selectedUser)}
          </div>
        </div>

        <div className="access-control-section">
          <h4>Roles, domains, and projects</h4>
          <p>Assign as many global, domain, and project bindings as this user needs.</p>
          {renderUserBindingDraftEditor(editBindingDrafts, setEditBindingDrafts, false)}
        </div>
      </form>
    )
  }

  const renderUserInspector = () => {
    if (!selectedUser) return null
    const selectedUsage = usageForUser(selectedUser, userBuckets)
    return (
      <section className="access-inspector access-panel" id="access-user-details" aria-label="Selected user details">
        <div className="access-panel-header">
          <div>
            <h3 ref={userInspectorHeadingRef} tabIndex={-1}>User details: {selectedUser.display_name || selectedUser.email || selectedUser.subject}</h3>
            <p>{selectedUser.display_name || selectedUser.email || selectedUser.subject}</p>
          </div>
        </div>
        <div className="access-inspector-title">
          <span className={`access-status-badge ${userStatusBadge(selectedUser).tone}`}>{userStatusBadge(selectedUser).label}</span>
          <strong>{selectedUser.subject}</strong>
        </div>
        <dl className="access-detail-grid">
          <div><dt>Email</dt><dd>{selectedUser.email || 'None'}</dd></div>
          <div><dt>Last seen</dt><dd>{formatTimestamp(selectedUser.last_seen_at)}</dd></div>
          <div><dt>Created</dt><dd>{formatTimestamp(selectedUser.created_at)}</dd></div>
          <div><dt>Updated</dt><dd>{formatTimestamp(selectedUser.updated_at)}</dd></div>
          <div><dt>Usage</dt><dd>{canViewUserActivity ? usageSummary(selectedUsage) : 'Unavailable'}</dd></div>
        </dl>

        <div className="access-control-section access-readonly-section">
          <h4>Role bindings</h4>
          <div className="access-binding-list readonly">
            {selectedUser.bindings?.map(binding => (
              <div className="access-binding-row" key={binding.id || bindingSignature(binding)}>
                <div>
                  <strong>{ROLE_LABELS[binding.role] || binding.role}</strong>
                  <span>{SCOPE_LABELS[binding.scope_type] || binding.scope_type} · {bindingLabel(binding, projects, domains, applicationRepository)}</span>
                </div>
              </div>
            ))}
            {selectedUser.directory_bindings?.map(binding => (
              <div className="access-binding-row" key={binding.id}>
                <div>
                  <strong>{ROLE_LABELS[binding.role] || binding.role}</strong>
                  <span>{SCOPE_LABELS[binding.scope_type] || binding.scope_type} · {bindingLabel(binding, projects, domains, applicationRepository)} · via {directoryBindingSource(binding)}</span>
                  {(binding.scope_type === 'domain' || binding.scope_type === 'application_repository') && <span>Includes current and future projects in this scope.</span>}
                </div>
              </div>
            ))}
            {!selectedUser.bindings?.length && !selectedUser.directory_bindings?.length && (
              <p className="access-muted">No role bindings assigned.</p>
            )}
          </div>
        </div>
        {entra && canManageUserLifecycle && selectedUser.identity_provider !== 'entra' && !selectedUser.subject.startsWith('local:') && (
          <div className="access-control-section">
            <label>Verified Entra object ID <input value={legacyLink.userID === selectedUser.id ? legacyLink.objectID : ''} onChange={event => setLegacyLink({ userID: selectedUser.id, objectID: event.target.value })} /></label>
            <button className="btn btn-secondary btn-sm" type="button" disabled={accessMutationBusy || legacyLink.userID !== selectedUser.id || !legacyLink.objectID.trim()} onClick={() => {
              void runAccessMutation(async () => {
                try {
                  const user = await api.linkLegacyEntraUser(selectedUser.id, selectedUser.subject, legacyLink.objectID.trim())
                  publishAuthoritativeUser(user)
                  setLegacyLink(previous => previous.userID === user.id ? { userID: '', objectID: '' } : previous)
                  setUserActionError('')
                  setUserActionMessage('Linked the Entra identity.')
                } catch (error: unknown) {
                  setUserActionError(getErrorMessage(error, 'Unable to link the Entra identity'))
                }
              })
            }}>Link Entra identity</button>
          </div>
        )}
        <div className="access-account-actions">
          <button className="btn btn-primary btn-sm" type="button" onClick={() => editUser(selectedUser)} disabled={accessMutationBusy || !canManageUserBindings}>Edit</button>
          {renderUserLifecycleButtons(selectedUser)}
        </div>
      </section>
    )
  }

  // A scoped role list (one role per scope id) shared by every service-account scope tier.
  const renderScopedRoleList = (
    label: string,
    description: string,
    items: { id: string; name: string }[],
    emptyHint: string,
    rolesKey: 'projectRoles' | 'domainRoles' | 'applicationRepositoryRoles',
    defaultRole: string,
    current: ServiceAccountForm,
    setter: Dispatch<SetStateAction<ServiceAccountForm>>,
  ) => (
    <div className="access-control-section" data-setting-field="access.accounts.scoped_roles">
      <div>
        <h4>{label}</h4>
        <p>{description}</p>
      </div>
      <div className="access-project-role-list">
        {items.length > 0 ? items.map(item => {
          const selectedRole = current[rolesKey][item.id]
          return (
            <div className="access-project-role-row" key={item.id}>
              <label className="access-project-checkbox">
                <input
                  type="checkbox"
                  checked={Boolean(selectedRole)}
                  onChange={event => setter(prev => {
                    const next = { ...prev[rolesKey] }
                    if (event.target.checked) {
                      next[item.id] = selectedRole || defaultRole
                    } else {
                      delete next[item.id]
                    }
                    return { ...prev, [rolesKey]: next }
                  })}
                />
                <span>{item.name}</span>
              </label>
              <select
                aria-label={`Role for ${item.name}`}
                value={selectedRole || defaultRole}
                disabled={!selectedRole}
                onChange={event => setter(prev => ({ ...prev, [rolesKey]: { ...prev[rolesKey], [item.id]: event.target.value } }))}
              >
                {SCOPED_ROLE_OPTIONS.map(option => (
                  <option key={option.id} value={option.id}>{option.label}</option>
                ))}
              </select>
            </div>
          )
        }) : (
          <p className="access-muted">{emptyHint}</p>
        )}
      </div>
    </div>
  )

  // Global roles, token scopes, and the project/domain/repository role pickers — shared by
  // the create form and the inline edit form so both can grant all four scope tiers. The
  // create form passes the active preset's project role as the default; edit defaults to viewer.
  const renderServiceAccountRoleControls = (current: ServiceAccountForm, setter: Dispatch<SetStateAction<ServiceAccountForm>>, projectDefaultRole = 'viewer') => (
    <>
      <div className="access-control-section" data-setting-field="access.accounts.global_roles">
        <div>
          <h4>Global roles</h4>
          <p>System-wide RBAC roles granted to this key.</p>
        </div>
        <div className="access-chip-row">
          {GLOBAL_ROLE_OPTIONS.map(option => (
            <button
              key={option.id}
              type="button"
              data-setting-field="access.accounts.global_roles"
              aria-pressed={current.globalRoles.includes(option.id)}
              className={`access-chip ${current.globalRoles.includes(option.id) ? 'active' : ''}`}
              onClick={() => setter(prev => ({ ...prev, globalRoles: toggleValue(prev.globalRoles, option.id) }))}
            >
              {option.label}
            </button>
          ))}
        </div>
      </div>

      <div className="access-control-section" data-setting-field="access.accounts.scopes">
        <div>
          <h4>Token scopes</h4>
          <p>Scopes are enforced in addition to RBAC roles.</p>
        </div>
        <div className="access-chip-row">
          {SCOPE_OPTIONS.map(option => (
            <button
              key={option.id}
              type="button"
              data-setting-field="access.accounts.scopes"
              aria-pressed={current.scopes.includes(option.id)}
              className={`access-chip ${current.scopes.includes(option.id) ? 'active' : ''}`}
              onClick={() => setter(prev => ({ ...prev, scopes: toggleValue(prev.scopes, option.id) }))}
            >
              {option.label}
            </button>
          ))}
        </div>
        {current.scopes.includes('automation:*') && (
          <div className="access-alert warning" role="status">
            automation:* is a broad token scope. RBAC still applies, but the key will not be narrowed by per-feature token scopes.
          </div>
        )}
      </div>

      {renderScopedRoleList('Project roles', 'Project-scoped role assignments.', projects.map(project => ({ id: project.id, name: project.name })), 'Create or select a project to assign project-scoped roles.', 'projectRoles', projectDefaultRole, current, setter)}
      {renderScopedRoleList('Domain roles', 'Domain-scoped role assignments.', (domains || []).map(domain => ({ id: domain.id, name: domain.name })), 'No domains available to assign domain-scoped roles.', 'domainRoles', 'viewer', current, setter)}
      {applicationRepository ? renderScopedRoleList('Repository roles', 'Application-repository-scoped role assignments.', [{ id: applicationRepository.id, name: applicationRepository.name }], '', 'applicationRepositoryRoles', 'viewer', current, setter) : null}
    </>
  )

  const renderServiceAccountStatusAlert = () =>
    (actionError || actionMessage) ? (
      <div className={`access-alert ${actionError ? 'error' : 'success'}`} role={actionError ? 'alert' : 'status'}>
        {actionError || actionMessage}
        {accountsLoadFailed && (
          <button className="btn btn-secondary btn-sm" type="button" onClick={() => { void loadAccounts() }} disabled={loading || accessMutationBusy}>
            Retry accounts
          </button>
        )}
      </div>
    ) : null

  const renderAccountMetadataFields = (
    current: ServiceAccountForm,
    setter: Dispatch<SetStateAction<ServiceAccountForm>>,
    nameErrorMessage: string | undefined,
    contactErrorMessage: string | undefined,
    rotationErrorMessage: string | undefined,
    ids: typeof createAccountIds,
    dirtyState: { name: boolean; contact: boolean; rotationDays: boolean },
    setDirtyState: Dispatch<SetStateAction<{ name: boolean; contact: boolean; rotationDays: boolean }>>,
    setTouchedState: Dispatch<SetStateAction<{ name: boolean; contact: boolean; rotationDays: boolean }>>,
    mode: 'create' | 'edit',
  ) => (
    <div className="access-form-grid">
      <FormField label="Service account name" htmlFor={ids.name} dataSettingField="access.accounts.name" error={nameErrorMessage}>
        <input
          value={current.name}
          onChange={event => {
            setDirtyState(prev => ({ ...prev, name: true }))
            setter(prev => ({ ...prev, name: event.target.value }))
          }}
          onBlur={event => {
            if (dirtyState.name || event.currentTarget.value.trim()) {
              setTouchedState(prev => ({ ...prev, name: true }))
            }
          }}
          placeholder={mode === 'create' ? 'Nightly CI' : undefined}
          aria-invalid={nameErrorMessage ? 'true' : 'false'}
        />
      </FormField>
      <FormField label="Description" htmlFor={ids.description} dataSettingField="access.accounts.description">
        <input value={current.description} onChange={event => setter(prev => ({ ...prev, description: event.target.value }))} placeholder={mode === 'create' ? 'Runs nightly smoke coverage' : undefined} />
      </FormField>
      <FormField label="Owner" htmlFor={ids.owner} dataSettingField="access.accounts.owner">
        <input value={current.owner} onChange={event => setter(prev => ({ ...prev, owner: event.target.value }))} placeholder="team or person responsible" />
      </FormField>
      <FormField label="Contact email" htmlFor={ids.contact} dataSettingField="access.accounts.contact" error={contactErrorMessage}>
        <input
          type="email"
          autoComplete="email"
          autoCorrect="off"
          autoCapitalize="none"
          spellCheck={false}
          value={current.contact}
          onChange={event => {
            setDirtyState(prev => ({ ...prev, contact: true }))
            setter(prev => ({ ...prev, contact: event.target.value }))
          }}
          onBlur={event => {
            if (dirtyState.contact || event.currentTarget.value.trim()) {
              setTouchedState(prev => ({ ...prev, contact: true }))
            }
          }}
          placeholder="oncall@example.com"
          aria-invalid={contactErrorMessage ? 'true' : 'false'}
        />
      </FormField>
      <FormField label="Expires at" htmlFor={ids.expiresAt} dataSettingField="access.accounts.expires_at">
        <input type="datetime-local" value={current.expiresAt} onChange={event => setter(prev => ({ ...prev, expiresAt: event.target.value }))} />
      </FormField>
      <FormField label="Rotation interval (days)" htmlFor={ids.rotationDays} dataSettingField="access.accounts.rotation_days" error={rotationErrorMessage}>
        <input
          type="number"
          min={mode === 'create' ? 1 : 0}
          step={1}
          value={current.rotationDays}
          onChange={event => {
            setDirtyState(prev => ({ ...prev, rotationDays: true }))
            setter(prev => ({ ...prev, rotationDays: event.target.value }))
          }}
          onBlur={event => {
            if (dirtyState.rotationDays || event.currentTarget.value.trim()) {
              setTouchedState(prev => ({ ...prev, rotationDays: true }))
            }
          }}
          placeholder={mode === 'create' ? '90' : undefined}
          aria-invalid={rotationErrorMessage ? 'true' : 'false'}
        />
      </FormField>
    </div>
  )

  const renderAccountManagementPanel = () => {
    if (!selectedAccount || !accountEditMode) return null
    const additionalEntries = additionalScopedRoleEntries(selectedAccount, projects, domains, applicationRepository)
    const primaryBadge = accountBadges(selectedAccount)[0]
    return (
      <form
        className="access-account-management access-control-editor"
        id="access-account-editor"
        noValidate
        onSubmit={event => {
          event.preventDefault()
          void updateAccount(selectedAccount)
        }}
      >
        <div className="access-control-section">
          <div className="access-section-heading">
            <div>
              <h4 ref={accountEditorHeadingRef} tabIndex={-1}>Edit account</h4>
              <p>Profile updates, rotation policy, and access changes apply to {selectedAccount.name}.</p>
            </div>
            {primaryBadge && <span className={`access-status-badge ${primaryBadge.tone}`}>{primaryBadge.label}</span>}
          </div>
          {renderAccountMetadataFields(
            editAccountForm,
            setEditAccountForm,
            showEditAccountNameError ? 'Service account name is required.' : undefined,
            showEditAccountContactError ? 'Enter a valid email address.' : undefined,
            showEditAccountRotationError ? editAccountRotationError : undefined,
            editAccountIds,
            editAccountDirty,
            setEditAccountDirty,
            setEditAccountTouched,
            'edit',
          )}
          {renderServiceAccountStatusAlert()}
          <div className="access-account-actions">
            <button className="btn btn-primary btn-sm" type="submit" disabled={accessMutationBusy || !canManageServiceAccounts}>Save changes</button>
            <button className="btn btn-secondary btn-sm" type="button" onClick={cancelEditAccount} disabled={accessMutationBusy}>Cancel</button>
          </div>
        </div>
        <div className="access-control-section">
          {renderServiceAccountRoleControls(editAccountForm, setEditAccountForm)}
          {additionalEntries.length > 0 && (
            <div className="access-control-section access-readonly-section">
              <h4>Additional roles</h4>
              <p>These roles are retained unless that scope is removed or replaced.</p>
              <div className="access-binding-list readonly">
                {additionalEntries.map(entry => (
                  <div className="access-binding-row" key={entry.key}>
                    <div>
                      <strong>{entry.label}</strong>
                      <span>{entry.roles.map(role => ROLE_LABELS[role] || role).join(', ')}</span>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      </form>
    )
  }

  const renderAccountInspector = () => {
    if (!selectedAccount) return null
    const roles = accountRoleList(selectedAccount)
    const accessLabels = accountAccessLabels(selectedAccount, projects, domains)
    return (
      <section className="access-inspector access-panel" id="access-account-details" aria-label="Selected service account details">
        <div className="access-panel-header">
          <div>
            <h3>Account details</h3>
            <p>{selectedAccount.name}</p>
          </div>
        </div>
        <div className="access-badge-row">
          {accountBadges(selectedAccount).map(badge => (
            <span className={`access-status-badge ${badge.tone}`} key={badge.label}>{badge.label}</span>
          ))}
        </div>
        <dl className="access-detail-grid">
          <div><dt>Description</dt><dd>{selectedAccount.description || 'None'}</dd></div>
          <div><dt>Owner</dt><dd>{selectedAccount.owner_id || 'Unassigned'}</dd></div>
          <div><dt>Contact</dt><dd>{selectedAccount.contact_email || 'None'}</dd></div>
          <div><dt>Roles</dt><dd>{formatRoleList(roles)}</dd></div>
          <div><dt>Scopes</dt><dd>{(selectedAccount.scopes || ['automation:*']).join(', ')}</dd></div>
          <div><dt>Access</dt><dd>{accessLabels.join(' | ') || 'Global only'}</dd></div>
          <div><dt>Last used</dt><dd>{formatTimestamp(selectedAccount.last_used_at)}</dd></div>
          <div><dt>Rotated</dt><dd>{formatTimestamp(selectedAccount.key_rotated_at)}</dd></div>
          <div><dt>Rotation due</dt><dd>{formatTimestamp(selectedAccount.rotation_due_at)}</dd></div>
          <div><dt>Expires</dt><dd>{selectedAccount.expires_at ? formatTimestamp(selectedAccount.expires_at) : 'No expiration'}</dd></div>
          <div><dt>Created</dt><dd>{formatTimestamp(selectedAccount.created_at)}</dd></div>
          <div><dt>Updated</dt><dd>{formatTimestamp(selectedAccount.updated_at)}</dd></div>
        </dl>
        <div className="access-account-actions">
          <button className="btn btn-primary btn-sm" type="button" onClick={() => editAccount(selectedAccount)} disabled={accessMutationBusy || !canManageServiceAccounts}>Edit</button>
          <button className="btn btn-secondary btn-sm" type="button" onClick={() => rotateAccount(selectedAccount)} disabled={accessMutationBusy || !canManageServiceAccounts}>Rotate key</button>
          <button className="btn btn-secondary btn-sm" type="button" onClick={() => setAccountActive(selectedAccount, !selectedAccount.active)} disabled={accessMutationBusy || !canManageServiceAccounts}>
            {selectedAccount.active ? 'Disable access' : 'Enable access'}
          </button>
          <button className="btn btn-ghost btn-sm access-danger-action" type="button" onClick={() => deleteAccount(selectedAccount)} disabled={accessMutationBusy || !canManageServiceAccounts}>Delete</button>
        </div>
      </section>
    )
  }

  const [reviewExportMessage, setReviewExportMessage] = useState('')
  const exportReview = async () => {
    if (!accessReview) return
    try {
      const rows: unknown[][] = [['type', 'id', 'name', 'priority', 'flags', 'owner', 'generated_at']]
      for (const user of accessReview.users) rows.push(['user', user.id, user.display_name || user.subject, reviewPriority(user.flags), user.flags.join('; '), '', accessReview.generated_at])
      for (const account of accessReview.service_accounts) rows.push(['service_account', account.id, account.name, reviewPriority(account.flags), account.flags.join('; '), accounts.find(item => item.id === account.id)?.owner_id || '', accessReview.generated_at])
      if (await downloadBlob(csvBlob(rows), 'apexload-access-review.csv') !== 'cancelled') setReviewExportMessage('Access review export downloaded.')
    } catch (error) { setReviewExportMessage(getErrorMessage(error, 'Unable to export access review')) }
  }
  const inspectReviewUser = async (id: string, subject: string) => {
    try {
      const user = await api.getAuthUser(id)
      if (!user) throw new Error('User is no longer available. Refresh the review.')
      usersLoadGenerationRef.current += 1
      authoritativeUsersRef.current.set(user.id, { entity: user, listScope: dataSignature({ domainID: '', projectID: '', query: subject.trim(), role: '', status: '' }), isSatisfiedBy: (serverUser, authoritativeUser) => userMutationStateSignature(serverUser) === userMutationStateSignature(authoritativeUser) })
      invalidateEditSession(editUserSessionGenRef, inFlightUpdateUserRef)
      editingUserIDRef.current = ''
      editingUserSnapshotRef.current = null
      entraUserEditBaselineRef.current = null
      setSelectedUserEditMode(false)
      setUserFilters({ query: subject, status: '', role: '', domainID: '', projectID: '' })
      setUsers([user]); setSelectedUserID(id); openRightRailDetails(); setUserSubTab('existing')
    } catch (error) { setAccessReviewError(getErrorMessage(error, 'Unable to inspect user')) }
  }
  const inspectReviewAccount = async (id: string) => {
    try {
      const response = await api.listAuthServiceAccounts()
      const refreshed = response.service_accounts || []
      if (!refreshed.some(account => account.id === id)) throw new Error('Account is no longer available. Refresh the review.')
      accountsLoadGenerationRef.current += 1
      setAccounts(refreshed)
      invalidateEditSession(editAccountSessionGenRef, inFlightUpdateAccountRef)
      editingAccountIDRef.current = ''
      setAccountEditMode(false)
      setAccountFilters({ query: '', status: '', role: '', scope: '', domainID: '', projectID: '' })
      setSelectedAccountID(id); openRightRailDetails(); setServiceAccountSubTab('existing')
    } catch (error) { setAccessReviewError(getErrorMessage(error, 'Unable to inspect service account')) }
  }

  const renderAccessReview = () => {
    if (accessReviewLoading) return <LoadingState inline what="access review" />
    if (accessReviewError) return <div className="access-error" role="alert">{accessReviewError} <button type="button" className="btn btn-secondary btn-sm" onClick={() => void loadAccessReview()}>Retry access review</button></div>
    if (!accessReview) return <EmptyState compact title="No access review data." />
    const { users: reviewUsers, service_accounts: reviewAccounts, stale_after_days } = accessReview
    return (
      <div className="access-review" data-setting-field="access.review.queue">
        {reviewUsers.length === 0 && reviewAccounts.length === 0 && <p role="status">Nothing to review — no stale, unbound, over-privileged, or expiring principals.</p>}
        <button className="btn btn-secondary" type="button" data-setting-field="access.review.queue" onClick={() => void exportReview()}>Export access review CSV</button>
        {reviewExportMessage && <p role="status">{reviewExportMessage}</p>}
        <p>Deployment-wide findings as of {formatTimestamp(accessReview.generated_at)}. Informational findings include disabled identities. Use Inspect to change access or rotate keys, then refresh to verify the finding is resolved.</p>
        <p className="setting-desc">
          Principals worth a periodic look. Users are flagged stale after {stale_after_days} days without sign-in.
          {' '}
          <button type="button" className="btn btn-ghost btn-sm" data-setting-field="access.review.queue" onClick={() => loadAccessReview()}>Refresh</button>
        </p>
        {reviewUsers.length > 0 && (
          <section>
            <h4>Users ({reviewUsers.length})</h4>
            <div className="access-table-wrap" data-table-pagination="off" tabIndex={0} role="region" aria-labelledby={reviewUsersCaptionId}>
              <table className="access-data-table access-review-table">
                <caption id={reviewUsersCaptionId} className="sr-only">Flagged users</caption>
                <thead><tr><th scope="col">User</th><th scope="col">Global roles</th><th scope="col">Last seen</th><th scope="col">Priority / reasons</th><th scope="col">Action</th></tr></thead>
                <tbody>
                  {reviewUsers.map(u => {
                    const displayLabel = u.display_name || u.subject
                    return (
                      <tr key={u.id}>
                        <td><button type="button" className="access-row-primary" onClick={() => void inspectReviewUser(u.id, u.subject)}>{displayLabel}</button></td>
                        <td className="cell-mono">{(u.global_roles || []).join(', ') || '—'}</td>
                        <td>{u.last_seen_at ? new Date(u.last_seen_at).toLocaleDateString() : 'never'}</td>
                        <td><strong className="access-review-priority">{reviewPriority(u.flags)}</strong>{u.flags.map(f => <span key={f} className="access-flag-badge">{f.replace(/_/g, ' ')}</span>)}</td>
                        <td><button type="button" className="btn btn-secondary btn-sm" aria-label={`Inspect user ${displayLabel}`} onClick={() => void inspectReviewUser(u.id, u.subject)}>Inspect user</button></td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          </section>
        )}
        {reviewAccounts.length > 0 && (
          <section>
            <h4>Service accounts ({reviewAccounts.length})</h4>
            <div className="access-table-wrap" data-table-pagination="off" tabIndex={0} role="region" aria-labelledby={reviewAccountsCaptionId}>
              <table className="access-data-table access-review-table">
                <caption id={reviewAccountsCaptionId} className="sr-only">Flagged service accounts</caption>
                <thead><tr><th scope="col">Account</th><th scope="col">Scopes</th><th scope="col">Last used</th><th scope="col">Priority / reasons</th><th scope="col">Action</th></tr></thead>
                <tbody>
                  {reviewAccounts.map(a => (
                    <tr key={a.id}>
                      <td><button type="button" className="access-row-primary" onClick={() => void inspectReviewAccount(a.id)}>{a.name}</button><span className="access-row-meta">Owner: {accounts.find(item => item.id === a.id)?.owner_id || 'Unassigned'}</span></td>
                      <td className="cell-mono">{(a.scopes || []).join(', ') || '—'}</td>
                      <td>{a.last_used_at ? new Date(a.last_used_at).toLocaleDateString() : 'never'}</td>
                      <td><strong className="access-review-priority">{reviewPriority(a.flags)}</strong>{a.flags.map(f => <span key={f} className="access-flag-badge">{f.replace(/_/g, ' ')}</span>)}</td>
                      <td><button type="button" className="btn btn-secondary btn-sm" aria-label={`Inspect account ${a.name}`} onClick={() => void inspectReviewAccount(a.id)}>Inspect account</button></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>
        )}
      </div>
    )
  }

  const renderActivityInspector = () => {
    if (!selectedActivity) return null
    return (
      <AuditEventDetailsCard
        id="access-activity-details"
        event={selectedActivity}
        projects={projects}
        domains={domains}
        ariaLabel="Selected activity event details"
        className="access-inspector"
      />
    )
  }

  const detailsSlot = currentAccessView === 'users'
    ? renderUserInspector()
    : currentAccessView === 'accounts'
      ? renderAccountInspector()
      : currentAccessView === 'events'
        ? renderActivityInspector()
        : null

  return (
    <div className={`page access-page settings-tabbed-layout has-settings-right-rail${rightRailCollapsed ? ' right-rail-collapsed' : ''}`}>
      {/* Totals only: counts that follow filters or loaded pages mislead. */}
      <AccessNavigation
        currentView={currentAccessView}
        currentHash={currentHash}
        onSelectView={view => runGuarded(() => setAccessView(view))}
        counts={effectiveAccessCounts}
        canViewPeople={accessWorkspaceAvailable}
        canUseUsers={canUseUsers}
        canManageDirectory={canManageDirectory}
        canManageServiceAccounts={canManageServiceAccounts}
        canViewUserActivity={canViewUserActivity}
        canManageDomainFeatures={canManageSystem}
        canViewAudit={canViewAudit}
        canAccessSecurityPolicies={canAccessSecurityPolicies ?? Boolean(canManageSystem || canManageProjects)}
      />
      <div className="section-layout-main" ref={accessMainCallbackRef}>
      <ReturnBanner returnTo={returnTo} owner="access" />
      <div className="page-header">
        <div>
          <h2>Access</h2>
          <p className="page-subtitle">Users, automation keys, and activity across domains and projects.</p>
        </div>
        {!hasTopbarContributionProvider && (
          <div className="access-header-actions">
            <span className={`access-permission-badge ${effectiveAccessLoading ? '' : accessWorkspaceAvailable ? 'healthy' : 'danger'}`}>
              {effectiveAccessLoading ? 'Checking permissions…' : accessWorkspaceAvailable ? 'Access workspace available' : 'Read-only session'}
            </span>
          </div>
        )}
      </div>

      {effectiveAccessLoading && (
        <LoadingState inline what="Access permissions" />
      )}

      {currentAccessView === 'directory-mappings' && canManageDirectory && <DirectoryMappingsWorkspace projects={projects} domains={domains} repository={applicationRepository} allowGlobal={canManageUserLifecycle} graphEnabled={authStatus?.graph_enabled ?? false} />}

      {activeTab === 'users' && currentAccessView !== 'directory-mappings' && canUseUsers && (
        <section className="access-workspace access-workspace-full" role="tabpanel" aria-label="Users access workspace">
          <article className="access-panel access-table-panel">
            <div className="access-panel-header">
              <div>
                <h3 data-access-section-heading="users" tabIndex={-1}>Users</h3>
                <p>
                  {usersLoading
                    ? 'Loading users…'
                    : usersTotal === 0
                      ? '0 users'
                      : `Showing ${users.length} of ${usersTotal} user${usersTotal === 1 ? '' : 's'}${usersLoadingMore ? ' · Loading more…' : users.length < usersTotal && !usersExhausted ? ' · scroll for more' : ''}${usersTotal > users.length || userSort.field !== 'user' || userSort.direction !== 'asc' ? ' · sorted within loaded page' : ''}`}
                </p>
              </div>
            </div>
            <TabList className="access-subtab-row" role="tablist" aria-label="User workspace views" onKeyDown={handleTabKey}>
              <button type="button" role="tab" aria-selected={userSubTab === 'existing'} className={`access-subtab ${userSubTab === 'existing' ? 'active' : ''}`} onClick={() => runGuarded(() => setUserSubTab('existing'))} tabIndex={(userSubTab === 'existing') ? 0 : -1}>Existing users</button>
              {canManageUserLifecycle && (
                <button type="button" role="tab" aria-selected={userSubTab === 'onboard'} className={`access-subtab ${userSubTab === 'onboard' ? 'active' : ''}`} onClick={() => runGuarded(() => setUserSubTab('onboard'))} tabIndex={(userSubTab === 'onboard') ? 0 : -1}>Onboard users</button>
              )}
            </TabList>

            {userSubTab === 'existing' && (
              <>
                <form
                  className="access-table-toolbar"
                  role="search"
                  aria-label="Filter users"
                  data-setting-field="access.users.filters"
                  onSubmit={event => event.preventDefault()}
                >
                  <label>
                    <span>Search</span>
                    <input
                      type="search"
                      autoComplete="off"
                      autoCorrect="off"
                      autoCapitalize="none"
                      spellCheck={false}
                      value={userFilters.query}
                      onChange={event => setUserFilters(prev => ({ ...prev, query: event.target.value }))}
                      placeholder="name, email, role, scope"
                    />
                  </label>
                  <label>
                    <span>Status</span>
                    <select value={userFilters.status} onChange={event => setUserFilters(prev => ({ ...prev, status: event.target.value }))}>
                      <option value="">All statuses</option>
                      <option value="active">Active</option>
                      <option value="disabled">Disabled</option>
                    </select>
                  </label>
                  <label>
                    <span>Role</span>
                    <select value={userFilters.role} onChange={event => setUserFilters(prev => ({ ...prev, role: event.target.value }))}>
                      <option value="">All roles</option>
                      {roleFilterOptions.map(role => <option key={role} value={role}>{ROLE_LABELS[role] || role}</option>)}
                    </select>
                  </label>
                  <label>
                    <span>Domain</span>
                    <select value={userFilters.domainID} onChange={event => setUserFilters(prev => ({ ...prev, domainID: event.target.value }))}>
                      <option value="">All domains</option>
                      {domains.map(domain => <option key={domain.id} value={domain.id}>{domain.name}</option>)}
                    </select>
                  </label>
                  <label>
                    <span>Project</span>
                    <select value={userFilters.projectID} onChange={event => setUserFilters(prev => ({ ...prev, projectID: event.target.value }))}>
                      <option value="">All projects</option>
                      {projects.map(project => <option key={project.id} value={project.id}>{project.name}</option>)}
                    </select>
                  </label>
                </form>

                {(userActionError || userActionMessage) && (
                  <div className={`access-alert ${userActionError ? 'error' : 'success'}`} role={userActionError ? 'alert' : 'status'}>
                    {userActionError || userActionMessage}
                    {usersLoadFailed && (
                      <button className="btn btn-secondary btn-sm" type="button" onClick={() => { void loadUsers() }} disabled={usersLoading || accessMutationBusy}>
                        Retry users
                      </button>
                    )}
                  </div>
                )}

                <label className="access-column-choice" data-setting-field="access.users.columns"><input type="checkbox" checked={showUserMetadata} onChange={event => setShowUserMetadata(event.target.checked)} /> Show email, dates and usage columns</label>
                <div ref={usersScrollRef} onScroll={handleUsersScroll} className="access-table-wrap" tabIndex={0} role="region" aria-labelledby={usersCaptionId}>
                  <table className={`access-data-table access-users-table ${showUserMetadata ? '' : 'access-columns-compact'}`} data-table-pagination="off">
                    <caption id={usersCaptionId} className="sr-only">Users</caption>
                    <thead>
                      <tr>
                        <SortHeader label="User" field="user" sort={userSort} onSort={field => setUserSort(prev => nextSort(prev, field, userSortDefaults))} />
                        <SortHeader label="Status" field="status" sort={userSort} onSort={field => setUserSort(prev => nextSort(prev, field, userSortDefaults))} />
                        <SortHeader label="Email" field="email" sort={userSort} onSort={field => setUserSort(prev => nextSort(prev, field, userSortDefaults))} />
                        <SortHeader label="Roles" field="roles" sort={userSort} onSort={field => setUserSort(prev => nextSort(prev, field, userSortDefaults))} />
                        <SortHeader label="Domains / projects" field="access" sort={userSort} onSort={field => setUserSort(prev => nextSort(prev, field, userSortDefaults))} />
                        <SortHeader label="Last seen" field="last_seen" sort={userSort} onSort={field => setUserSort(prev => nextSort(prev, field, userSortDefaults))} />
                        <SortHeader label="Created" field="created" sort={userSort} onSort={field => setUserSort(prev => nextSort(prev, field, userSortDefaults))} />
                        <SortHeader label="Updated" field="updated" sort={userSort} onSort={field => setUserSort(prev => nextSort(prev, field, userSortDefaults))} />
                        <SortHeader label="Usage" field="usage" sort={userSort} onSort={field => setUserSort(prev => nextSort(prev, field, userSortDefaults))} numeric />
                        <th scope="col">Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {filteredUsers.map(user => {
                        const roles = userRoleList(user)
                        const accessLabels = userAccessLabels(user, projects, domains, applicationRepository)
                        const usage = usageForUser(user, userBuckets)
                        const selected = selectedUserID === user.id && !rightRailCollapsed
                        return (
                          <tr key={user.id} className={selected ? 'selected' : ''} onClick={() => selectUser(user)}>
                        <td>
                              <button
                                type="button"
                                className="access-row-primary"
                                onClick={event => {
                                  event.stopPropagation()
                                  selectUser(user)
                                }}
                              >
                                {user.display_name || user.email || user.subject}
                              </button>
                              <span className="access-row-meta">{user.subject}</span>
                            </td>
                            <td><span className={`access-status-badge ${userStatusBadge(user).tone}`}>{userStatusBadge(user).label}</span></td>
                            <td>{user.email || 'None'}</td>
                            <td>{roles.length > 0 ? roles.map(role => <span className="access-table-chip" key={role}>{ROLE_LABELS[role] || role}</span>) : 'None'}</td>
                            <td><span className="access-table-stack">{accessLabels.join(' | ') || 'No role bindings'}</span></td>
                            <td>{formatTimestamp(user.last_seen_at)}</td>
                            <td>{formatTimestamp(user.created_at)}</td>
                            <td>{formatTimestamp(user.updated_at)}</td>
                            <td className="num">{canViewUserActivity ? usageSummary(usage) : 'Unavailable'}</td>
                        <td aria-label="User actions">
                              <div className="access-table-actions">
                                <button className="btn btn-secondary btn-sm" type="button" aria-label={`Inspect ${user.display_name || user.email || user.subject}`} onClick={event => { event.stopPropagation(); selectUser(user) }}>Inspect</button>
                                <button className="btn btn-secondary btn-sm" type="button" aria-label={`Edit ${user.display_name || user.email || user.subject}`} onClick={event => { event.stopPropagation(); editUser(user) }} disabled={accessMutationBusy || !canManageUserBindings}>Edit</button>
                                <button className="btn btn-ghost btn-sm" type="button" aria-label={`${user.active ? 'Disable' : 'Enable'} access for ${user.display_name || user.email || user.subject}`} onClick={event => { event.stopPropagation(); setUserActive(user, !user.active) }} disabled={accessMutationBusy || !canManageUserLifecycle}>
                                  {user.active ? 'Disable access' : 'Enable access'}
                                </button>
                              </div>
                            </td>
                          </tr>
                        )
                      })}
                    </tbody>
                  </table>
                  {filteredUsers.length === 0 && (
                    <EmptyState
                      title={Object.values(userFilters).some(Boolean) ? 'No users match these filters.' : 'No users in this scope.'}
                      hint={Object.values(userFilters).some(Boolean)
                        ? 'Clear search or filters to see other users.'
                        : canManageUserLifecycle
                          ? 'Open Onboard users to create the first account.'
                          : 'Only users in your permitted scope are shown. Ask an identity administrator to create an account.'}
                    />
                  )}
                </div>
                {renderUserManagementPanel()}
              </>
            )}

            {userSubTab === 'onboard' && canManageUserLifecycle && (
              <form
                noValidate
                onSubmit={event => {
                  event.preventDefault()
                  void createUser()
                }}
              >
                <p className="access-onboarding-help">This creates an access record, not an identity-provider account. No invitation or password is sent. {resolvedAuthMode === 'dev' || resolvedAuthMode === 'disabled' ? 'Development bypass is active; roles take effect when an identity-based authentication mode is enabled.' : resolvedAuthMode === 'local' ? 'Local Test Login uses the configured test personas; this form does not create a new local login.' : 'Create the identity in your configured provider first, copy its stable subject here, and have the user sign in through the deployment’s normal login flow.'} <a href={settingsHrefForAuth}>Review authentication setup</a></p>
                <div className="access-form-grid">
                  {entra && authStatus?.graph_enabled && <EntraDirectorySearch kind="users" onSelect={item => {
                    setUserForm(previous => ({ ...previous, subject: item.id, displayName: item.display_name }))
                    setOnboardDirty(previous => ({ ...previous, subject: true }))
                    // A restore applies only to the identity that was refused.
                    setOffboardedConflict(false)
                    setRestoreOffboarded(false)
                  }} />}
                  <FormField
                    label={entra ? "Entra object ID" : "Subject"}
                    htmlFor={newUserSubjectId}
                    dataSettingField="access.users.subject"
                    hint="The stable user identifier supplied by your identity provider, not the display name. Ask your identity administrator for this value."
                    error={showOnboardSubjectError ? 'Subject is required.' : undefined}
                  >
                    <input
                      value={userForm.subject}
                      onChange={event => {
                        setOnboardDirty(prev => ({ ...prev, subject: true }))
                        setUserForm(prev => ({ ...prev, subject: event.target.value }))
                        // A restore applies only to the identity that was refused.
                        setOffboardedConflict(false)
                        setRestoreOffboarded(false)
                      }}
                      onBlur={event => {
                        if (onboardDirty.subject || event.currentTarget.value.trim()) {
                          setOnboardTouched(prev => ({ ...prev, subject: true }))
                        }
                      }}
                      placeholder={entra ? "00000000-0000-0000-0000-000000000000" : "oidc-subject-or-upstream-user"}
                      autoCorrect="off"
                      autoCapitalize="none"
                      spellCheck={false}
                      aria-invalid={showOnboardSubjectError ? 'true' : 'false'}
                    />
                  </FormField>
                  {entra && offboardedConflict && canManageUserLifecycle && (
                    <label className="settings-checkbox-label">
                      <input type="checkbox" checked={restoreOffboarded} onChange={event => setRestoreOffboarded(event.target.checked)} />
                      <span>Restore this offboarded Microsoft identity and onboard it again</span>
                    </label>
                  )}
                  <FormField label="Email" htmlFor={newUserEmailId} dataSettingField="access.users.email" error={showOnboardEmailError ? 'Enter a valid email address.' : undefined}>
                    <input
                      type="email"
                      autoComplete="email"
                      autoCorrect="off"
                      autoCapitalize="none"
                      spellCheck={false}
                      value={userForm.email}
                      onChange={event => {
                        setOnboardDirty(prev => ({ ...prev, email: true }))
                        setUserForm(prev => ({ ...prev, email: event.target.value }))
                      }}
                      onBlur={event => {
                        if (onboardDirty.email || event.currentTarget.value.trim()) {
                          setOnboardTouched(prev => ({ ...prev, email: true }))
                        }
                      }}
                      placeholder="person@example.com"
                      aria-invalid={showOnboardEmailError ? 'true' : 'false'}
                    />
                  </FormField>
                  <FormField label="Display name" htmlFor={newUserDisplayNameId} dataSettingField="access.users.display_name">
                    <input
                      autoComplete="name"
                      value={userForm.displayName}
                      onChange={event => setUserForm(prev => ({ ...prev, displayName: event.target.value }))}
                      placeholder="Jordan Lee"
                    />
                  </FormField>
                </div>
                <div className="access-control-section">
                  <h4>Initial permissions</h4><p>Viewer can inspect results. Editor can author and run tests. Project Admin additionally manages project access and settings.</p>
                  <p>Assign the user's starting global, domain, and project roles before the account is created.</p>
                  {renderUserBindingDraftEditor(onboardBindingDrafts, setOnboardBindingDrafts)}
                </div>
                {(userActionError || userActionMessage) && (
                  <div className={`access-alert ${userActionError ? 'error' : 'success'}`} role={userActionError ? 'alert' : 'status'}>
                    {userActionError || userActionMessage}
                    {usersLoadFailed && (
                      <button className="btn btn-secondary btn-sm" type="button" onClick={() => { void loadUsers() }} disabled={usersLoading || accessMutationBusy}>
                        Retry users
                      </button>
                    )}
                  </div>
                )}
                <div className="access-form-actions">
                  <button className="btn btn-primary" type="submit" disabled={accessMutationBusy || !canManageUserLifecycle}>
                    Create user
                  </button>
                </div>
              </form>
            )}
          </article>
        </section>
      )}

      {activeTab === 'service_accounts' && canManageServiceAccounts && (
        <section className="access-workspace access-workspace-full" role="tabpanel" aria-label="Service accounts access workspace">
          <article className="access-panel access-table-panel">
            <div className="access-panel-header">
              <div>
                <h3 data-access-section-heading="accounts" tabIndex={-1}>Service accounts</h3>
                <p>{loading ? 'Loading service accounts…' : `${filteredAccounts.length} of ${accounts.length} automation principals`}</p>
              </div>
            </div>
            {accessReviewAttention && (accessReviewAttention.accountsFlagged > 0 || accessReviewAttention.denials > 0) && (
              <div className="access-alert access-attention-banner">
                {accessReviewAttention.accountsFlagged > 0 && (
                  <span>{accessReviewAttention.accountsFlagged} service account(s) have review findings. Inspect the reasons below, including unused accounts, rotation, expiry and scope. </span>
                )}
                {accessReviewAttention.denials > 0 && (
                  <span>{accessReviewAttention.denials} recent access denial(s). </span>
                )}
                {canManageUserLifecycle && canViewUserActivity && (
                  <button type="button" className="btn btn-ghost btn-sm" onClick={() => runGuarded(() => { setActivitySubTab('review') })}>Open access review</button>
                )}
              </div>
            )}
            <TabList className="access-subtab-row" role="tablist" aria-label="Service account workspace views" onKeyDown={handleTabKey}>
              <button type="button" role="tab" aria-selected={serviceAccountSubTab === 'existing'} className={`access-subtab ${serviceAccountSubTab === 'existing' ? 'active' : ''}`} onClick={() => runGuarded(() => setServiceAccountSubTab('existing'))} tabIndex={(serviceAccountSubTab === 'existing') ? 0 : -1}>Existing accounts</button>
              <button type="button" role="tab" aria-selected={serviceAccountSubTab === 'generate'} className={`access-subtab ${serviceAccountSubTab === 'generate' ? 'active' : ''}`} onClick={() => runGuarded(() => setServiceAccountSubTab('generate'))} tabIndex={(serviceAccountSubTab === 'generate') ? 0 : -1} disabled={!canManageServiceAccounts}>Create service account</button>
            </TabList>

            {serviceAccountSubTab === 'existing' && (
              <>
                <form
                  className="access-table-toolbar"
                  role="search"
                  aria-label="Filter service accounts"
                  data-setting-field="access.accounts.filters"
                  onSubmit={event => event.preventDefault()}
                >
                  <label>
                    <span>Search</span>
                    <input
                      type="search"
                      autoComplete="off"
                      autoCorrect="off"
                      autoCapitalize="none"
                      spellCheck={false}
                      value={accountFilters.query}
                      onChange={event => setAccountFilters(prev => ({ ...prev, query: event.target.value }))}
                      placeholder="account, scope, role"
                    />
                  </label>
                  <label>
                    <span>Status</span>
                    <select value={accountFilters.status} onChange={event => setAccountFilters(prev => ({ ...prev, status: event.target.value }))}>
                      <option value="">All statuses</option>
                      <option value="active">Active</option>
                      <option value="disabled">Disabled</option>
                      <option value="expired">Expired</option>
                      <option value="rotation_due">Rotation due</option>
                      <option value="never_used">Never used</option>
                    </select>
                  </label>
                  <label>
                    <span>Role</span>
                    <select value={accountFilters.role} onChange={event => setAccountFilters(prev => ({ ...prev, role: event.target.value }))}>
                      <option value="">All roles</option>
                      {roleFilterOptions.map(role => <option key={role} value={role}>{ROLE_LABELS[role] || role}</option>)}
                    </select>
                  </label>
                  <label>
                    <span>Scope</span>
                    <select value={accountFilters.scope} onChange={event => setAccountFilters(prev => ({ ...prev, scope: event.target.value }))}>
                      <option value="">All scopes</option>
                      {scopeFilterOptions.map(scope => <option key={scope} value={scope}>{SCOPE_OPTIONS.find(option => option.id === scope)?.label || scope}</option>)}
                    </select>
                  </label>
                  <label>
                    <span>Domain</span>
                    <select value={accountFilters.domainID} onChange={event => setAccountFilters(prev => ({ ...prev, domainID: event.target.value }))}>
                      <option value="">All domains</option>
                      {domains.map(domain => <option key={domain.id} value={domain.id}>{domain.name}</option>)}
                    </select>
                  </label>
                  <label>
                    <span>Project</span>
                    <select value={accountFilters.projectID} onChange={event => setAccountFilters(prev => ({ ...prev, projectID: event.target.value }))}>
                      <option value="">All projects</option>
                      {projects.map(project => <option key={project.id} value={project.id}>{project.name}</option>)}
                    </select>
                  </label>
                </form>

                {!(selectedAccount && accountEditMode) && renderServiceAccountStatusAlert()}

                <label className="access-column-choice"><input type="checkbox" checked={showAccountMetadata} onChange={event => setShowAccountMetadata(event.target.checked)} /> Show last use, rotation, expiry and update columns</label>
                <div className="access-table-wrap" data-table-pagination="off" tabIndex={0} role="region" aria-labelledby={accountsCaptionId}>
                  <table className={`access-data-table access-accounts-table ${showAccountMetadata ? '' : 'access-columns-compact'}`}>
                    <caption id={accountsCaptionId} className="sr-only">Service accounts</caption>
                    <thead>
                      <tr>
                        <SortHeader label="Account" field="account" sort={accountSort} onSort={field => setAccountSort(prev => nextSort(prev, field, accountSortDefaults))} />
                        <SortHeader label="Status" field="status" sort={accountSort} onSort={field => setAccountSort(prev => nextSort(prev, field, accountSortDefaults))} />
                        <SortHeader label="Roles" field="roles" sort={accountSort} onSort={field => setAccountSort(prev => nextSort(prev, field, accountSortDefaults))} />
                        <SortHeader label="Domains / projects" field="access" sort={accountSort} onSort={field => setAccountSort(prev => nextSort(prev, field, accountSortDefaults))} />
                        <SortHeader label="Scopes" field="scopes" sort={accountSort} onSort={field => setAccountSort(prev => nextSort(prev, field, accountSortDefaults))} />
                        <SortHeader label="Last used" field="last_used" sort={accountSort} onSort={field => setAccountSort(prev => nextSort(prev, field, accountSortDefaults))} />
                        <SortHeader label="Rotation due" field="rotation_due" sort={accountSort} onSort={field => setAccountSort(prev => nextSort(prev, field, accountSortDefaults))} />
                        <SortHeader label="Expires" field="expires" sort={accountSort} onSort={field => setAccountSort(prev => nextSort(prev, field, accountSortDefaults))} />
                        <SortHeader label="Updated" field="updated" sort={accountSort} onSort={field => setAccountSort(prev => nextSort(prev, field, accountSortDefaults))} />
                        <th scope="col">Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {filteredAccounts.map(account => {
                        const selected = selectedAccountID === account.id && !rightRailCollapsed
                        const roles = accountRoleList(account)
                        const accessLabels = accountAccessLabels(account, projects, domains)
                        return (
                          <tr key={account.id} className={selected ? 'selected' : ''} onClick={() => selectAccount(account)}>
                            <td>
                              <button type="button" className="access-row-primary" onClick={event => { event.stopPropagation(); selectAccount(account) }}>
                                {account.name}
                              </button>
                              <span className="access-row-meta">{account.description || 'No description'}</span>
                            </td>
                            <td>
                              <div className="access-badge-row">
                                {accountBadges(account).map(badge => (
                                  <span className={`access-status-badge ${badge.tone}`} key={badge.label}>{badge.label}</span>
                                ))}
                              </div>
                            </td>
                            <td>{roles.length > 0 ? roles.map(role => <span className="access-table-chip" key={role}>{ROLE_LABELS[role] || role}</span>) : 'None'}</td>
                            <td><span className="access-table-stack">{accessLabels.join(' | ') || 'Global only'}</span></td>
                            <td><span className="access-table-stack">{(account.scopes || ['automation:*']).join(', ')}</span></td>
                            <td>{formatTimestamp(account.last_used_at)}</td>
                            <td>{formatTimestamp(account.rotation_due_at)}</td>
                            <td>{account.expires_at ? formatTimestamp(account.expires_at) : 'No expiration'}</td>
                            <td>{formatTimestamp(account.updated_at)}</td>
                            <td aria-label="Service account actions">
                              <div className="access-table-actions">
                                <button className="btn btn-secondary btn-sm" type="button" aria-label={`Inspect ${account.name}`} onClick={event => { event.stopPropagation(); selectAccount(account) }}>Inspect</button>
                                <button className="btn btn-secondary btn-sm" type="button" aria-label={`Edit ${account.name}`} onClick={event => { event.stopPropagation(); editAccount(account) }} disabled={accessMutationBusy || !canManageServiceAccounts}>Edit</button>
                                <button className="btn btn-secondary btn-sm" type="button" aria-label={`Rotate key for ${account.name}`} onClick={event => { event.stopPropagation(); rotateAccount(account) }} disabled={accessMutationBusy || !canManageServiceAccounts}>Rotate key</button>
                                <button className="btn btn-ghost btn-sm" type="button" aria-label={`${account.active ? 'Disable' : 'Enable'} access for ${account.name}`} onClick={event => { event.stopPropagation(); setAccountActive(account, !account.active) }} disabled={accessMutationBusy || !canManageServiceAccounts}>
                                  {account.active ? 'Disable access' : 'Enable access'}
                                </button>
                                <button className="btn btn-ghost btn-sm access-danger-action" type="button" aria-label={`Delete ${account.name}`} onClick={event => { event.stopPropagation(); deleteAccount(account) }} disabled={accessMutationBusy || !canManageServiceAccounts}>Delete</button>
                              </div>
                            </td>
                          </tr>
                        )
                      })}
                    </tbody>
                  </table>
                  {filteredAccounts.length === 0 && (
                    <EmptyState
                      title={Object.values(accountFilters).some(Boolean) ? 'No service accounts match these filters.' : 'No service accounts yet.'}
                      hint={Object.values(accountFilters).some(Boolean) ? 'Adjust search or filters.' : 'Open Create service account to provision an automation key.'}
                    />
                  )}
                </div>
                {renderAccountManagementPanel()}
              </>
            )}

            {serviceAccountSubTab === 'generate' && canManageServiceAccounts && (
              <form
                noValidate
                onSubmit={event => {
                  event.preventDefault()
                  void createAccount()
                }}
              >
                <div className="access-preset-grid" data-setting-field="access.accounts.preset">
                  {PURPOSE_PRESETS.map(preset => (
                    <button
                      key={preset.id}
                      type="button"
                      data-setting-field="access.accounts.preset"
                      aria-pressed={form.purpose === preset.id}
                      className={`access-preset-card ${form.purpose === preset.id ? 'active' : ''}`}
                      onClick={() => applyPreset(preset)}
                    >
                      <strong>{preset.label}</strong>
                      <span>{preset.description}</span>
                    </button>
                  ))}
                </div>

                {renderAccountMetadataFields(
                  form,
                  setForm,
                  showCreateAccountNameError ? 'Service account name is required.' : undefined,
                  showCreateAccountContactError ? 'Enter a valid email address.' : undefined,
                  showCreateAccountRotationError ? accountRotationError : undefined,
                  createAccountIds,
                  createAccountDirty,
                  setCreateAccountDirty,
                  setCreateAccountTouched,
                  'create',
                )}

                {renderServiceAccountRoleControls(form, setForm, presetByID(form.purpose).projectRole || 'viewer')}

                {renderServiceAccountStatusAlert()}

                <div className="access-form-actions">
                  <button className="btn btn-primary" type="submit" disabled={accessMutationBusy || !canManageServiceAccounts}>
                    Create account
                  </button>
                </div>
              </form>
            )}
          </article>
        </section>
      )}

      {activeTab === 'activity' && canViewUserActivity && (
        <section className="access-workspace access-workspace-full" role="tabpanel" aria-label="Activity access workspace">
          <article className="access-panel access-table-panel">
            <div className="access-panel-header">
              <div>
                <h3 data-access-section-heading={activitySubTab} tabIndex={-1}>{activitySubTab === 'events' ? 'Audit events' : activitySubTab === 'usage' ? 'Usage by user' : 'Access review'}</h3>
                <p>{activitySubTab === 'events' ? (activityStreamMeta.loading || !activityStreamMeta.hasSettled) ? 'Loading events…' : activityStreamMeta.loadFailed ? 'Audit events unavailable' : `${activityStreamMeta.count} event${activityStreamMeta.count === 1 ? '' : 's'} loaded${activityStreamMeta.hasMore ? ' · older events available' : ''}` : activitySubTab === 'usage' ? 'Usage by user and matching runs' : 'Review flagged identities and their assigned roles'}</p>
              </div>
            </div>
            <TabList className="access-subtab-row" role="tablist" aria-label="Audit & review views" onKeyDown={handleTabKey}>
              <button type="button" role="tab" aria-selected={activitySubTab === 'events'} className={`access-subtab ${activitySubTab === 'events' ? 'active' : ''}`} onClick={() => setActivitySubTab('events')} tabIndex={(activitySubTab === 'events') ? 0 : -1}>Events</button>
              <button type="button" role="tab" aria-selected={activitySubTab === 'usage'} className={`access-subtab ${activitySubTab === 'usage' ? 'active' : ''}`} onClick={() => setActivitySubTab('usage')} tabIndex={(activitySubTab === 'usage') ? 0 : -1}>Usage by user</button>
              {canManageUserLifecycle && (
                <button type="button" role="tab" aria-selected={activitySubTab === 'review'} className={`access-subtab ${activitySubTab === 'review' ? 'active' : ''}`} onClick={() => setActivitySubTab('review')} tabIndex={(activitySubTab === 'review') ? 0 : -1}>Access review</button>
              )}
            </TabList>

            {activitySubTab === 'review' && canManageUserLifecycle && (
              <>
                {renderAccessReview()}
                <p className="setting-desc">
                  Need to preview what a user or service account can do in this scope?{' '}
                  <a href={settingsHref('roles', currentHash)}>Open Roles &amp; access matrix</a>.
                </p>
              </>
            )}

            {activitySubTab === 'events' && (
              <AuditTrailWorkspace
                mode="user-activity"
                canQuery={canViewUserActivity}
                canExportAll={canViewUserActivity}
                projects={projects}
                domains={domains}
                activeDomain={activeDomain}
                activeProject={activeProject}
                seedWorkspaceScope
                autoSelectFirst
                selectedEventId={selectedActivity?.id}
                highlightSelection={!rightRailCollapsed}
                initialFilter={savedActivityDraftRef.current}
                initialAppliedFilter={savedActivityAppliedRef.current}
                initialSnapshot={savedActivitySnapshotRef.current}
                onSelectEvent={(event, options) => {
                  setSelectedActivity(event)
                  if (options?.userInitiated && event) {
                    openRightRailDetails()
                  }
                }}
                onStateChange={meta => setActivityStreamMeta({ ...meta, hasSettled: Boolean(meta.hasSettled) })}
                onUsageLoaded={nextUsage => {
                  loadedActivityUsageWorkspaceRef.current = activityUsageWorkspaceKey
                  setActivityUsage(nextUsage)
                }}
                onFilterChange={next => {
                  savedActivityDraftRef.current = next
                  setActivityFilterForRail(next)
                }}
                onAppliedFilterChange={(nextApplied, nextSnapshot) => {
                  savedActivityAppliedRef.current = nextApplied
                  savedActivitySnapshotRef.current = nextSnapshot
                }}
              />
            )}

            {activitySubTab === 'usage' && canViewUserActivity && (
              <div data-setting-field="access.usage.window">
                <AccessUsagePanel key={`${activeDomain?.id || ""}:${activeProject?.id || ""}`} projects={projects} domains={domains} activeProject={activeProject} activeDomain={activeDomain} canQuery={canViewUserActivity} onFilterSummaryChange={setUsageWindowLabel} />
              </div>
            )}

          </article>
        </section>
      )}

      {issuedKey && (
        <AccessIssuedKeyModal
          issuedKey={issuedKey}
          copyMessage={copyMessage}
          onCopy={async () => {
            try {
              if (!navigator.clipboard?.writeText) {
                throw new Error('clipboard unavailable')
              }
              await navigator.clipboard.writeText(issuedKey.key)
              setCopyMessage('Copied')
            } catch {
              setCopyMessage('Copy unavailable')
            }
          }}
          onClose={() => {
            setIssuedKey(null)
            setCopyMessage('')
          }}
        />
      )}
      </div>
      <AccessRightRail
        hasDetailsTab={hasDetailsTab}
        detailsSlot={detailsSlot}
        detailsEmptyTitle={
          currentAccessView === 'users'
            ? 'No user selected'
            : currentAccessView === 'accounts'
              ? 'No service account selected'
              : 'No audit event selected'
        }
        detailsEmptyHint={
          currentAccessView === 'users'
            ? 'Select a user row to inspect role bindings, usage, and lifecycle controls.'
            : currentAccessView === 'accounts'
              ? 'Select a service account to inspect scopes, rotation cadence, and key actions.'
              : 'Select an audit event to inspect timestamp, actor, target resource, and metadata.'
        }
        detailsFocusTrigger={detailsFocusTrigger}
        destinationId={currentAccessView}
        scopeLabel={accessScopeLabel}
        persistenceText={accessPersistenceText}
        accessText={accessRoleText}
        selectedField={selectedFieldTarget}
        onClearSelection={() => setSelectedFieldTarget(null)}
        onJumpToSetting={handleJumpToAccessEntry}
        collapsed={rightRailCollapsed}
        onToggleCollapsed={toggleRightRailCollapsed}
        authStatus={authStatus}
        canManageSystem={canManageSystem}
        canAccessSecurityPolicies={canAccessSecurityPolicies}
        canManageProjects={canManageProjects}
        canUseUsers={canUseUsers}
        canManageUserLifecycle={canManageUserLifecycle}
        canManageServiceAccounts={canManageServiceAccounts}
        canViewUserActivity={canViewUserActivity}
        canViewAudit={canViewAudit}
        accessCounts={effectiveAccessCounts}
        settings={systemSettings}
        savedSettings={savedSystemSettings}
        loading={effectiveAccessLoading || systemSettingsLoading}
        loadFailed={systemSettingsLoadFailed}
        selectedDomain={activeDomain}
        selectedProject={activeProject}
        auditEventCount={canViewUserActivity && currentAccessView === 'events' && activityStreamMeta.hasSettled && !activityStreamMeta.loading && !activityStreamMeta.loadFailed ? activityStreamMeta.count : undefined}
        userDraftDirty={onboardDraftDirty || selectedUserDraftDirty}
        accountDraftDirty={accountCreationDraftDirty || selectedAccountDraftDirty}
        userFilters={userFilters}
        showUserMetadata={showUserMetadata}
        userDraft={userDraftForRail}
        accountFilters={accountFilters}
        accountDraft={accountDraftForRail}
        activityFilters={{
          actorSubject: activityFilterForRail.actorSubject,
          actorType: activityFilterForRail.actorType,
          domainID: activityFilterForRail.domainID,
          projectID: activityFilterForRail.projectID,
          action: activityFilterForRail.action,
          outcome: activityFilterForRail.status,
          createdAfter: activityFilterForRail.createdAfter,
          createdBefore: activityFilterForRail.createdBefore,
        }}
        usageWindowLabel={usageWindowLabel}
        reviewSummary={accessReviewAttention ? {
          totalAttention: accessReviewAttention.total,
          usersFlagged: accessReviewAttention.usersFlagged,
          accountsFlagged: accessReviewAttention.accountsFlagged,
          denials: accessReviewAttention.denials,
        } : undefined}
      />
    </div>
  )
}
