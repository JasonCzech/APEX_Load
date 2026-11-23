import type { DashboardAuthStatus, DashboardSystemSettings, Domain, Project } from '../types'
import type { AccessNavigationCounts } from './AccessNavigation'
import { formatRuntimeAuthModeLabel, type DomainFeaturesSummary } from './accessHelpCatalog'
import {
  buildConfiguredSettingsSummary,
  filterConfiguredSettingsGroups,
  type ConfiguredFilterMode,
  type ConfiguredSettingEntry,
  type ConfiguredSettingsGroup,
  type ConfiguredSettingsSummary,
} from './settingsConfiguredSummaryModel'
import { destinationTitle } from './settingsNavigation'
import type { DraftRedactionRule } from './settingsPageFormatters'

export type {
  ConfiguredFilterMode,
  ConfiguredSettingEntry,
  ConfiguredSettingsGroup,
  ConfiguredSettingsSummary,
}

export { filterConfiguredSettingsGroups }

export interface BuildConfiguredAccessInput {
  canManageSystem: boolean
  canReadSystemSettings?: boolean
  canAccessSecurityPolicies?: boolean
  canManageProjects?: boolean
  canUseUsers?: boolean
  canManageUserLifecycle?: boolean
  canManageServiceAccounts?: boolean
  canViewUserActivity?: boolean
  canViewAudit?: boolean
  authStatus?: DashboardAuthStatus
  accessCounts?: AccessNavigationCounts
  settings?: DashboardSystemSettings
  savedSettings?: DashboardSystemSettings
  loading?: boolean
  loadFailed?: boolean
  selectedDomain?: Domain | null
  selectedProject?: Project | null
  projectDraftRules?: DraftRedactionRule[]
  featureSummary?: DomainFeaturesSummary
  auditEventCount?: number
  userDraftDirty?: boolean
  accountDraftDirty?: boolean
}

export function buildConfiguredAccessSummary(input: BuildConfiguredAccessInput): ConfiguredSettingsSummary {
  const {
    canManageSystem,
    canReadSystemSettings,
    canAccessSecurityPolicies,
    canManageProjects = false,
    canUseUsers = false,
    canManageUserLifecycle = false,
    canManageServiceAccounts = false,
    canViewUserActivity = false,
    canViewAudit = false,
    authStatus,
    accessCounts,
    settings,
    savedSettings,
    loading = false,
    loadFailed = false,
    selectedDomain,
    selectedProject,
    projectDraftRules,
    featureSummary,
    auditEventCount,
    userDraftDirty = false,
    accountDraftDirty = false,
  } = input

  const canOpenSecurityPolicies = canAccessSecurityPolicies ?? Boolean(canManageSystem || canManageProjects)

  const identityEntries: ConfiguredSettingEntry[] = []
  if (canUseUsers) {
    identityEntries.push({
      id: 'access.identity.users',
      key: 'access.identity.users',
      label: 'Users directory',
      destinationId: 'users',
      destinationTitle: 'Users',
      domSelector: '[data-access-section-heading="users"]',
      valueText: typeof accessCounts?.users === 'number'
        ? `${accessCounts.users} user${accessCounts.users === 1 ? '' : 's'}`
        : 'Loading…',
      nonDefault: false,
      unsaved: userDraftDirty,
      canJump: true,
    })
  }
  if (canManageServiceAccounts) {
    identityEntries.push({
      id: 'access.identity.service_accounts',
      key: 'access.identity.service_accounts',
      label: 'Service accounts',
      destinationId: 'accounts',
      destinationTitle: 'Service accounts',
      domSelector: '[data-access-section-heading="accounts"]',
      valueText: typeof accessCounts?.accounts === 'number'
        ? `${accessCounts.accounts} service account${accessCounts.accounts === 1 ? '' : 's'}`
        : 'Loading…',
      nonDefault: false,
      unsaved: accountDraftDirty,
      canJump: true,
    })
  }
  if (canManageUserLifecycle) {
    const attention = accessCounts?.reviewAttention ?? 0
    identityEntries.push({
      id: 'access.identity.review',
      key: 'access.identity.review',
      label: 'Access review queue',
      destinationId: 'review',
      destinationTitle: 'Access review',
      domSelector: '[data-access-section-heading="review"]',
      valueText: attention > 0
        ? `${attention} item${attention === 1 ? '' : 's'} needing review`
        : 'Clear',
      nonDefault: attention > 0,
      unsaved: false,
      canJump: Boolean(canViewUserActivity),
    })
  }
  const actorLabel = authStatus?.user?.display_name || authStatus?.user?.subject || (authStatus?.authenticated === false ? 'Unauthenticated' : 'Current operator')
  identityEntries.push({
    id: 'access.identity.session',
    key: 'access.identity.session',
    label: 'Active session',
    destinationId: 'users',
    destinationTitle: 'Users',
    valueText: authStatus?.mode ? `${actorLabel} · ${formatRuntimeAuthModeLabel(authStatus.mode)}` : actorLabel,
    nonDefault: false,
    unsaved: false,
    canJump: false,
  })

  const deploymentRestricted = !loading && (
    canReadSystemSettings !== undefined
      ? (!canManageSystem && !canReadSystemSettings)
      : (!canManageSystem && (!settings || loadFailed))
  )
  const systemSettingsReady = !deploymentRestricted && Boolean(settings && savedSettings && !loading && !loadFailed)
  const settingsSummary = buildConfiguredSettingsSummary({
    mode: 'workspace',
    canManageSystem,
    authStatus,
    settings: systemSettingsReady ? settings : undefined,
    savedSettings: systemSettingsReady ? savedSettings : undefined,
    loading: deploymentRestricted ? false : loading,
    loadFailed: deploymentRestricted ? false : loadFailed,
    selectedDomain,
    selectedProject,
    projectDraftRules,
    theme: 'dark',
    personalPreferences: { tableRows: 10, motion: 'system' },
    wordWrap: true,
  })
  const baseAccessEntries = systemSettingsReady
    ? (settingsSummary.groups.find(group => group.id === 'access-security')?.entries || [])
    : []
  const baseWorkspaceEntries = settingsSummary.groups.find(group => group.id === 'workspaces')?.entries || []

  const authEntries: ConfiguredSettingEntry[] = baseAccessEntries.filter(entry => entry.key.startsWith('auth.'))
  if (authEntries.length === 0) {
    authEntries.push({
      id: 'access.auth.runtime_mode',
      key: 'auth.mode',
      label: 'Active authentication mode',
      destinationId: 'authentication',
      destinationTitle: destinationTitle('authentication'),
      valueText: deploymentRestricted
        ? (authStatus?.mode
            ? formatRuntimeAuthModeLabel(authStatus.mode)
            : 'System admin required for policy edit')
        : loading
          ? 'Loading…'
          : loadFailed
            ? 'Unavailable'
            : authStatus?.mode
              ? formatRuntimeAuthModeLabel(authStatus.mode)
              : canManageSystem
                ? 'Loading…'
                : 'System admin required for policy edit',
      nonDefault: Boolean(authStatus?.mode && authStatus.mode !== 'dev'),
      unsaved: false,
      canJump: canManageSystem && !loading && !loadFailed && !deploymentRestricted,
    })
  }

  const governanceEntries: ConfiguredSettingEntry[] = []
  if (canManageSystem) {
    const featureValue = featureSummary
      ? featureSummary.loading
        ? 'Loading…'
        : featureSummary.totalCount > 0
          ? `${featureSummary.enabledCount} of ${featureSummary.totalCount} enabled (${featureSummary.domainName || featureSummary.domainId})`
          : `All enabled (${featureSummary.domainName || featureSummary.domainId})`
      : selectedDomain
        ? `Manage per-domain gates (${selectedDomain.name})`
        : 'Manage per-domain gates'
    governanceEntries.push({
      id: 'features.toggle',
      key: 'features.toggle',
      label: 'Domain feature policy',
      destinationId: 'features',
      destinationTitle: destinationTitle('features'),
      domSelector: '#settings-section-feature-access [data-setting-field="features.domain"] select, #settings-section-feature-access [data-setting-field="features.toggle"] input[type="checkbox"]',
      valueText: featureValue,
      nonDefault: Boolean(featureSummary && featureSummary.disabledCount > 0),
      unsaved: Boolean(featureSummary?.dirty),
      canJump: true,
    })
  }
  const importEntry = baseAccessEntries.find(entry => entry.key === 'script_imports.allow_source_secret_migration')
  if (importEntry) {
    governanceEntries.push(importEntry)
  }
  governanceEntries.push({
    id: 'access.governance.roles',
    key: 'access.governance.roles',
    label: 'Roles & access matrix',
    destinationId: 'roles',
    destinationTitle: destinationTitle('roles'),
    domSelector: '#settings-governance-panel-service-account-apis [data-access-roles-heading], #settings-governance-panel-service-account-apis button, #settings-governance-panel-service-account-apis a',
    valueText: 'Built-in RBAC reference & effective grants',
    nonDefault: false,
    unsaved: false,
    canJump: canOpenSecurityPolicies,
  })
  governanceEntries.push(
    canViewUserActivity
      ? {
          id: 'access.governance.audit',
          key: 'access.governance.audit',
          label: 'Audit events',
          destinationId: 'events',
          destinationTitle: 'Audit & review',
          domSelector: '[data-access-section-heading="events"]',
          valueText: typeof auditEventCount === 'number'
            ? `${auditEventCount} recent event${auditEventCount === 1 ? '' : 's'}`
            : 'Recent security & policy audit trail',
          nonDefault: false,
          unsaved: false,
          canJump: true,
        }
      : {
          id: 'access.governance.audit',
          key: 'access.governance.audit',
          label: 'Governance audit',
          destinationId: 'audit',
          destinationTitle: destinationTitle('audit'),
          domSelector: '#settings-governance-panel-recent-audit-events input[name="action"]',
          valueText: typeof auditEventCount === 'number'
            ? `${auditEventCount} recent event${auditEventCount === 1 ? '' : 's'}`
            : 'Recent security & policy audit trail',
          nonDefault: false,
          unsaved: false,
          canJump: Boolean(canViewAudit),
        },
  )

  const projectRedactionEntry = baseWorkspaceEntries.find(entry => entry.key === 'project.redaction_rules')
  const projectEntries: ConfiguredSettingEntry[] = projectRedactionEntry
    ? [{
        ...projectRedactionEntry,
        canJump: Boolean(canManageProjects && selectedProject),
      }]
    : [{
        id: 'project.redaction_rules',
        key: 'project.redaction_rules',
        label: 'Project redaction rules',
        destinationId: 'redaction',
        destinationTitle: destinationTitle('redaction'),
        domSelector: '[data-setting-field="project.redaction_rules"] .project-redaction-rule-list input, [data-setting-field="project.redaction_rules"] > .settings-inline-actions button',
        valueText: selectedProject
          ? `${selectedProject.settings?.redaction_rules?.length ? `${selectedProject.settings.redaction_rules.length} custom` : 'Built-in only'} (${selectedProject.name})`
          : 'No active project selected',
        nonDefault: Boolean(selectedProject?.settings?.redaction_rules?.length),
        unsaved: false,
        canJump: Boolean(canManageProjects && selectedProject),
      }]

  const groups: ConfiguredSettingsGroup[] = [
    {
      id: 'identity-posture',
      title: 'Identity & automation posture',
      entries: identityEntries,
    },
    {
      id: 'authentication',
      title: 'Authentication & session',
      entries: authEntries,
    },
    {
      id: 'governance',
      title: 'Domain & import governance',
      entries: governanceEntries,
    },
    {
      id: 'project-protection',
      title: 'Project data protection',
      entries: projectEntries,
    },
  ].filter(group => group.entries.length > 0)

  const allEntries = groups.flatMap(group => group.entries)
  return {
    groups,
    totalCount: allEntries.length,
    nonDefaultCount: allEntries.filter(entry => entry.nonDefault).length,
    unsavedCount: allEntries.filter(entry => entry.unsaved).length,
    deploymentState: deploymentRestricted
      ? 'omitted'
      : settingsSummary.deploymentState,
  }
}
