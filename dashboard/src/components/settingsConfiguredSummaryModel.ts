import { type DashboardThemePreference } from '../hooks/useDashboardTheme'
import type { PersonalPreferences } from '../hooks/usePersonalPreferences'
import type {
  DashboardAuthStatus,
  DashboardSystemSettings,
  Domain,
  Project,
} from '../types'
import type { FleetPool } from '../types/fleet'
import {
  describeSelectedSettingValues,
  formatCatalogNumber,
  formatCatalogOptionLabel,
  formatCatalogText,
  formatDraftOrNumber,
  formatWebhookTokenState,
  SETTINGS_FIELD_HELP,
  type SettingsValueResolutionContext,
} from './settingsHelpCatalog'
import { type DraftRedactionRule } from './settingsPageFormatters'
import { DEFAULT_SETTINGS, TELEMETRY_BUDGET_DEFAULTS, type TelemetryBudgetKey } from './settingsPageModel'
import { destinationTitle } from './settingsNavigation'

export type ConfiguredFilterMode = 'all' | 'changed' | 'unsaved'

export interface ConfiguredSettingEntry {
  id: string
  key: string
  rowIndex?: number
  label: string
  destinationId: string
  destinationTitle: string
  focusFieldId?: string
  domSelector?: string
  valueText: string
  savedValueText?: string
  unsaved: boolean
  nonDefault: boolean
  sensitive?: boolean
  canJump: boolean
}

export interface ConfiguredSettingsGroup {
  id: string
  title: string
  entries: ConfiguredSettingEntry[]
}

export interface ConfiguredSettingsSummary {
  groups: ConfiguredSettingsGroup[]
  totalCount: number
  nonDefaultCount: number
  unsavedCount: number
  deploymentState: 'ready' | 'loading' | 'unavailable' | 'omitted'
}

export interface BuildConfiguredSettingsInput {
  mode: 'workspace' | 'personal'
  canManageSystem?: boolean
  deploymentRestricted?: boolean
  settings?: DashboardSystemSettings
  savedSettings?: DashboardSystemSettings
  capacityFieldDrafts?: Record<string, string>
  loading?: boolean
  loadFailed?: boolean
  selectedDomain?: Domain | null
  domainDraftName?: string
  domainDraftDescription?: string
  selectedProject?: Project | null
  projects?: Project[]
  fleetPools?: FleetPool[] | null
  projectDraftName?: string
  projectDraftMaxConcurrentTests?: string
  projectDraftMaxVUsers?: string
  projectDraftMaxVUsersPerTest?: string
  projectDraftMaxTestDurationMinutes?: string
  projectDraftRules?: DraftRedactionRule[]
  poolQuotaDraftDirty?: boolean
  projectDraftGitHubEnabled?: boolean
  projectDraftGitHubAllowedRepos?: string
  projectDraftGitHubAllowedBranches?: string
  projectDraftGitHubPathTemplate?: string
  projectDraftGitHubDefaultRepo?: string
  projectDraftGitHubDefaultBranch?: string
  projectDraftGitHubSyncDirectory?: string
  projectDraftGitHubAutomationIdentity?: string
  projectDraftGitHubAppInstallation?: string
  projectDraftGitHubRequirePR?: boolean
  projectDraftGitHubAllowDirect?: boolean
  projectDraftGitHubAllowImport?: boolean
  projectDraftGitHubAllowPush?: boolean
  projectDraftGitHubBulkSync?: boolean
  projectDraftGitHubAutoSync?: boolean
  projectDraftGitHubChecks?: boolean
  theme: DashboardThemePreference
  personalPreferences: PersonalPreferences
  wordWrap: boolean
  desktopSurface?: boolean
  desktopNotificationsEnabled?: boolean
  authStatus?: DashboardAuthStatus
}

interface ArrayRemovalEntryConfig {
  id: string
  key: string
  label: string
  destinationId: string
  domSelector: string
  currentCount: number
  savedCount: number
  singularNoun: string
  pluralNoun: string
}

function buildPartialRemovalEntry(config: ArrayRemovalEntryConfig): ConfiguredSettingEntry {
  const removedCount = config.savedCount - config.currentCount
  const savedNoun = config.savedCount === 1 ? config.singularNoun : config.pluralNoun
  const removedNoun = removedCount === 1 ? config.singularNoun : config.pluralNoun
  return {
    id: config.id,
    key: config.key,
    label: config.label,
    destinationId: config.destinationId,
    destinationTitle: destinationTitle(config.destinationId),
    domSelector: config.domSelector,
    valueText: `${removedCount} ${removedNoun} removed`,
    savedValueText: `${config.savedCount} saved ${savedNoun}`,
    unsaved: true,
    nonDefault: true,
    canJump: true,
  }
}

function makeEntryFromCatalog(
  key: string,
  context: SettingsValueResolutionContext,
  options?: {
    id?: string
    label?: string
    destinationId?: string
    focusFieldId?: string
    domSelector?: string
    rowIndex?: number
    canJump?: boolean
  },
): ConfiguredSettingEntry {
  const help = SETTINGS_FIELD_HELP[key]
  const resolved = describeSelectedSettingValues({ key, rowIndex: options?.rowIndex }, context)
  const destId = options?.destinationId || help?.destinationId || 'platform'
  return {
    id: options?.id || (options?.rowIndex !== undefined ? `${key}.${options.rowIndex}` : key),
    key,
    rowIndex: options?.rowIndex,
    label: options?.label || help?.label || key,
    destinationId: destId,
    destinationTitle: PERSONAL_DESTINATION_TITLES[destId] || destinationTitle(destId),
    focusFieldId: options?.focusFieldId,
    domSelector: options?.domSelector,
    valueText: resolved.currentValueText,
    savedValueText: resolved.savedValueText,
    unsaved: resolved.unsaved,
    nonDefault: resolved.nonDefault,
    sensitive: Boolean(help?.sensitive),
    canJump: options?.canJump ?? true,
  }
}

const PERSONAL_DESTINATION_TITLES: Readonly<Record<string, string>> = {
  'personal-appearance': 'Appearance',
  'personal-workspace': 'Tables & editor',
  'personal-notifications': 'Notifications',
  'personal-account': 'Account',
}

function buildPersonalGroup(
  input: BuildConfiguredSettingsInput,
  context: SettingsValueResolutionContext,
): ConfiguredSettingsGroup {
  const personalDest = (section: string) => (input.mode === 'personal' ? section : 'preferences')
  const entries: ConfiguredSettingEntry[] = [
    makeEntryFromCatalog('personal.theme', context, {
      destinationId: personalDest('personal-appearance'),
      domSelector: '#personal-theme',
    }),
    makeEntryFromCatalog('personal.motion', context, {
      destinationId: personalDest('personal-appearance'),
      domSelector: '#personal-motion',
    }),
    makeEntryFromCatalog('personal.table_rows', context, {
      destinationId: personalDest('personal-workspace'),
      domSelector: '#personal-table-rows',
    }),
    makeEntryFromCatalog('personal.word_wrap', context, {
      destinationId: personalDest('personal-workspace'),
      domSelector: '#personal-word-wrap',
    }),
  ]

  if (input.desktopSurface) {
    entries.push(
      makeEntryFromCatalog('personal.desktop_notifications', context, {
        destinationId: personalDest('personal-notifications'),
        domSelector: '[data-setting-field="personal.desktop_notifications"] input',
      }),
    )
  }

  if (input.mode === 'personal') {
    const accountLabel = input.authStatus?.user?.display_name
      || input.authStatus?.user?.subject
      || (input.authStatus?.mode === 'dev' ? 'Development preview' : 'Signed-in session')
    const provider = input.authStatus?.provider_name || input.authStatus?.mode
    entries.push({
      id: 'personal.account.summary',
      key: 'personal.account.summary',
      label: 'Signed-in account',
      destinationId: 'personal-account',
      destinationTitle: PERSONAL_DESTINATION_TITLES['personal-account'],
      valueText: provider ? `${accountLabel} (${provider})` : accountLabel,
      unsaved: false,
      nonDefault: false,
      canJump: false,
    })
  }

  return {
    id: 'personal',
    title: 'Personal',
    entries,
  }
}

function buildWorkspacesGroup(
  input: BuildConfiguredSettingsInput,
  context: SettingsValueResolutionContext,
): ConfiguredSettingsGroup | null {
  const entries: ConfiguredSettingEntry[] = []

  if (input.selectedDomain) {
    entries.push(
      makeEntryFromCatalog('domain.name', context, {
        destinationId: 'domains',
        domSelector: '#settings-domain-edit-name',
      }),
      makeEntryFromCatalog('domain.description', context, {
        destinationId: 'domains',
        domSelector: 'textarea[data-setting-field="domain.description"], [data-setting-field="domain.description"] textarea',
      }),
    )
  }

  if (input.selectedProject) {
    entries.push(
      makeEntryFromCatalog('project.name', context, {
        destinationId: 'projects',
        domSelector: '#settings-project-edit-name',
      }),
      makeEntryFromCatalog('project.max_concurrent_tests', context, {
        destinationId: 'limits',
        focusFieldId: 'project.max_concurrent_tests',
      }),
      makeEntryFromCatalog('project.max_vusers', context, {
        destinationId: 'limits',
        focusFieldId: 'project.max_vusers',
      }),
      makeEntryFromCatalog('project.max_vusers_per_test', context, {
        destinationId: 'limits',
        focusFieldId: 'project.max_vusers_per_test',
      }),
      makeEntryFromCatalog('project.max_test_duration_minutes', context, {
        destinationId: 'limits',
        focusFieldId: 'project.max_test_duration_minutes',
      }),
      makeEntryFromCatalog('project.pool_quotas', context, {
        destinationId: 'limits',
        domSelector: '[data-setting-field="project.pool_quotas"] .pp-list input:not(:disabled), [data-setting-field="project.pool_quotas"] .pp-toolbar select:not(:disabled)',
        canJump: input.canManageSystem ?? true,
      }),
      makeEntryFromCatalog('project.github.enabled', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.enabled"] input',
      }),
      makeEntryFromCatalog('project.github.allowed_repos', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.allowed_repos"] input',
      }),
      makeEntryFromCatalog('project.github.allowed_branches', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.allowed_branches"] input',
      }),
      makeEntryFromCatalog('project.github.path_template', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.path_template"] input',
      }),
      makeEntryFromCatalog('project.github.default_repo', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.default_repo"] input',
      }),
      makeEntryFromCatalog('project.github.default_branch', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.default_branch"] input',
      }),
      makeEntryFromCatalog('project.github.default_sync_directory', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.default_sync_directory"] input',
      }),
      makeEntryFromCatalog('project.github.automation_identity', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.automation_identity"] input',
      }),
      makeEntryFromCatalog('project.github.app_installation_id', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.app_installation_id"] input',
      }),
      makeEntryFromCatalog('project.github.require_pull_request', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.require_pull_request"] input',
      }),
      makeEntryFromCatalog('project.github.allow_direct_commit', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.allow_direct_commit"] input',
      }),
      makeEntryFromCatalog('project.github.allow_import', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.allow_import"] input',
      }),
      makeEntryFromCatalog('project.github.allow_push', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.allow_push"] input',
      }),
      makeEntryFromCatalog('project.github.bulk_sync_enabled', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.bulk_sync_enabled"] input',
      }),
      makeEntryFromCatalog('project.github.auto_sync_enabled', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.auto_sync_enabled"] input',
      }),
      makeEntryFromCatalog('project.github.checks_enabled', context, {
        destinationId: 'github-policy',
        domSelector: '[data-setting-field="project.github.checks_enabled"] input',
      }),
      makeEntryFromCatalog('project.redaction_rules', context, {
        destinationId: 'redaction',
        domSelector: '[data-setting-field="project.redaction_rules"] .project-redaction-rule-list input, [data-setting-field="project.redaction_rules"] > .settings-inline-actions button',
      }),
    )
  }

  if (entries.length === 0) return null
  return {
    id: 'workspaces',
    title: 'Workspaces',
    entries,
  }
}

export function buildConfiguredSettingsSummary(
  input: BuildConfiguredSettingsInput,
): ConfiguredSettingsSummary {
  const settings = input.settings ?? DEFAULT_SETTINGS
  const savedSettings = input.savedSettings ?? settings
  const context: SettingsValueResolutionContext = {
    settings,
    savedSettings,
    capacityFieldDrafts: input.capacityFieldDrafts,
    selectedDomain: input.selectedDomain,
    domainDraftName: input.domainDraftName,
    domainDraftDescription: input.domainDraftDescription,
    selectedProject: input.selectedProject,
    projectDraftName: input.projectDraftName,
    projectDraftMaxConcurrentTests: input.projectDraftMaxConcurrentTests,
    projectDraftMaxVUsers: input.projectDraftMaxVUsers,
    projectDraftMaxVUsersPerTest: input.projectDraftMaxVUsersPerTest,
    projectDraftMaxTestDurationMinutes: input.projectDraftMaxTestDurationMinutes,
    projectDraftRules: input.projectDraftRules,
    poolQuotaDraftDirty: input.poolQuotaDraftDirty,
    projectDraftGitHubEnabled: input.projectDraftGitHubEnabled,
    projectDraftGitHubAllowedRepos: input.projectDraftGitHubAllowedRepos,
    projectDraftGitHubAllowedBranches: input.projectDraftGitHubAllowedBranches,
    projectDraftGitHubPathTemplate: input.projectDraftGitHubPathTemplate,
    projectDraftGitHubDefaultRepo: input.projectDraftGitHubDefaultRepo,
    projectDraftGitHubDefaultBranch: input.projectDraftGitHubDefaultBranch,
    projectDraftGitHubSyncDirectory: input.projectDraftGitHubSyncDirectory,
    projectDraftGitHubAutomationIdentity: input.projectDraftGitHubAutomationIdentity,
    projectDraftGitHubAppInstallation: input.projectDraftGitHubAppInstallation,
    projectDraftGitHubRequirePR: input.projectDraftGitHubRequirePR,
    projectDraftGitHubAllowDirect: input.projectDraftGitHubAllowDirect,
    projectDraftGitHubAllowImport: input.projectDraftGitHubAllowImport,
    projectDraftGitHubAllowPush: input.projectDraftGitHubAllowPush,
    projectDraftGitHubBulkSync: input.projectDraftGitHubBulkSync,
    projectDraftGitHubAutoSync: input.projectDraftGitHubAutoSync,
    projectDraftGitHubChecks: input.projectDraftGitHubChecks,
    theme: input.theme,
    personalPreferences: input.personalPreferences,
    wordWrap: input.wordWrap,
    desktopNotificationsEnabled: input.desktopNotificationsEnabled,
  }

  const groups: ConfiguredSettingsGroup[] = [buildPersonalGroup(input, context)]

  if (input.mode === 'personal') {
    const entries = groups[0].entries
    return {
      groups,
      totalCount: entries.length,
      nonDefaultCount: entries.filter(entry => entry.nonDefault).length,
      unsavedCount: 0,
      deploymentState: 'omitted',
    }
  }

  const workspaceGroup = buildWorkspacesGroup(input, context)
  if (workspaceGroup) {
    groups.push(workspaceGroup)
  }

  let deploymentState: ConfiguredSettingsSummary['deploymentState'] = 'ready'
  if (input.loading) {
    deploymentState = 'loading'
  } else if (input.loadFailed) {
    deploymentState = 'unavailable'
  } else if (input.deploymentRestricted) {
    deploymentState = 'omitted'
  } else {
    // Platform
    const platformEntries: ConfiguredSettingEntry[] = [
      makeEntryFromCatalog('general.api_endpoint', context, { focusFieldId: 'general.api_endpoint' }),
      makeEntryFromCatalog('general.max_concurrent_tests', context, { focusFieldId: 'general.max_concurrent_tests' }),
      makeEntryFromCatalog('general.metrics_interval_seconds', context, { focusFieldId: 'general.metrics_interval_seconds' }),
      makeEntryFromCatalog('general.usage_snapshot_interval_seconds', context, { focusFieldId: 'general.usage_snapshot_interval_seconds' }),
      makeEntryFromCatalog('client_app.availability', context, { focusFieldId: 'client_app.availability' }),
      makeEntryFromCatalog('client_downloads.enabled', context, { focusFieldId: 'client_downloads.enabled' }),
      makeEntryFromCatalog('archive_retention.enabled', context, { focusFieldId: 'archive_retention.enabled' }),
      makeEntryFromCatalog('archive_retention.default_retention_days', context, { focusFieldId: 'archive_retention.default_retention_days' }),
      makeEntryFromCatalog('archive_retention.har_retention_days', context, { focusFieldId: 'archive_retention.har_retention_days' }),
      makeEntryFromCatalog('archive_retention.device_evidence_retention_days', context, { focusFieldId: 'archive_retention.device_evidence_retention_days' }),
      makeEntryFromCatalog('archive_retention.har_artifact_dir', context, { focusFieldId: 'archive_retention.har_artifact_dir' }),
    ]
    groups.push({ id: 'platform', title: 'Platform', entries: platformEntries })

    // Alerts & Scheduling
    const alertsEntries: ConfiguredSettingEntry[] = [
      makeEntryFromCatalog('thresholds.max_error_rate_pct', context, { focusFieldId: 'thresholds.max_error_rate_pct' }),
      makeEntryFromCatalog('thresholds.max_p99_latency_ms', context, { focusFieldId: 'thresholds.max_p99_latency_ms' }),
      makeEntryFromCatalog('thresholds.p99_latency_stop_consecutive_samples', context, { focusFieldId: 'thresholds.p99_latency_stop_consecutive_samples' }),
      makeEntryFromCatalog('thresholds.phase_latency', context, {
        domSelector: (settings.thresholds.phase_latency?.length ?? 0) > 0
          ? '#settings-section-thresholds .phase-latency-rules .phase-latency-rule select'
          : '#settings-section-thresholds .phase-latency-rules button:not(:disabled)',
      }),
      makeEntryFromCatalog('thresholds.max_avg_server_processing_ms', context, { focusFieldId: 'thresholds.max_avg_server_processing_ms' }),
      makeEntryFromCatalog('metric_slas.defaults', context, {
        domSelector: (settings.metric_slas?.defaults?.length ?? 0) > 0
          ? '#settings-section-metric-slas .metric-sla-row > summary'
          : '#settings-section-metric-slas .metric-sla-editor button:not(:disabled)',
      }),
      makeEntryFromCatalog('thresholds.max_avg_transfer_ms', context, { focusFieldId: 'thresholds.max_avg_transfer_ms' }),
      makeEntryFromCatalog('thresholds.fleet_constrained_available_slots', context, { focusFieldId: 'thresholds.fleet_constrained_available_slots' }),
      makeEntryFromCatalog('thresholds.fleet_saturated_available_slots', context, { focusFieldId: 'thresholds.fleet_saturated_available_slots' }),
      ...(Object.keys(TELEMETRY_BUDGET_DEFAULTS) as TelemetryBudgetKey[]).map(key =>
        makeEntryFromCatalog(`thresholds.${key}`, context, { focusFieldId: `thresholds.${key}` }),
      ),
    ]

    if (settings.notifications.webhooks.length === 0) {
      const savedCount = savedSettings.notifications.webhooks.length
      alertsEntries.push({
        id: 'notifications.webhooks.summary',
        key: 'notifications.webhooks',
        label: 'Notification routes',
        destinationId: 'notifications',
        destinationTitle: destinationTitle('notifications'),
        domSelector: '#settings-integrations-panel-notifications [data-setting-add="notifications.webhooks"]',
        valueText: '0 webhooks configured',
        savedValueText: savedCount > 0 ? `${savedCount} saved webhook${savedCount === 1 ? '' : 's'}` : undefined,
        unsaved: savedCount !== 0,
        nonDefault: false,
        canJump: true,
      })
    } else {
      settings.notifications.webhooks.forEach((hook, index) => {
        const prefixLabel = hook.name?.trim() || `Webhook ${index + 1}`
        const formatLabel = formatCatalogOptionLabel('notifications.webhooks.format', hook.format)
        const savedHook = savedSettings.notifications.webhooks[index]
        const urlEntry = makeEntryFromCatalog('notifications.webhooks.url', context, {
          id: `notifications.webhooks.${index}.url`,
          label: `${prefixLabel} (${formatLabel})`,
          rowIndex: index,
          domSelector: `[data-setting-field="notifications.webhooks.url"][data-setting-row-index="${index}"] input`,
        })
        const savedPrefixLabel = savedHook ? (savedHook.name?.trim() || `Webhook ${index + 1}`) : undefined
        const savedFormatLabel = savedHook ? formatCatalogOptionLabel('notifications.webhooks.format', savedHook.format) : undefined
        const hiddenDynatraceChanged = hook.format !== 'dynatrace' && Boolean(
          savedHook && (
            (hook.timeout_minutes ?? undefined) !== (savedHook.timeout_minutes ?? undefined)
            || (hook.entity_selector?.trim() || '') !== (savedHook.entity_selector?.trim() || '')
          ),
        )
        const rowHeaderChanged = !savedHook
          || (hook.name?.trim() || '') !== (savedHook.name?.trim() || '')
          || hook.format !== savedHook.format
          || hiddenDynatraceChanged
        const mergedUrlUnsaved = urlEntry.unsaved || rowHeaderChanged
        const mergedUrlSavedText = !savedHook || !mergedUrlUnsaved
          ? undefined
          : (rowHeaderChanged && !urlEntry.unsaved
            ? `${savedPrefixLabel} (${savedFormatLabel}) · ${formatCatalogText(savedHook.url)}`
            : urlEntry.savedValueText)
        alertsEntries.push(
          {
            ...urlEntry,
            unsaved: mergedUrlUnsaved,
            savedValueText: mergedUrlSavedText,
          },
          makeEntryFromCatalog('notifications.webhooks.events', context, {
            id: `notifications.webhooks.${index}.events`,
            label: `${prefixLabel} events`,
            rowIndex: index,
            domSelector: `[data-setting-field="notifications.webhooks.events"][data-setting-row-index="${index}"] select`,
          }),
          makeEntryFromCatalog('notifications.webhooks.enabled', context, {
            id: `notifications.webhooks.${index}.enabled`,
            label: `${prefixLabel} status`,
            rowIndex: index,
            focusFieldId: `notifications.webhooks.${index}.enabled`,
          }),
        )
        if (hook.format === 'dynatrace') {
          alertsEntries.push(
            makeEntryFromCatalog('notifications.webhooks.timeout_minutes', context, {
              id: `notifications.webhooks.${index}.timeout_minutes`,
              label: `${prefixLabel} timeout`,
              rowIndex: index,
              domSelector: `[data-setting-field="notifications.webhooks.timeout_minutes"][data-setting-row-index="${index}"] input`,
            }),
            makeEntryFromCatalog('notifications.webhooks.entity_selector', context, {
              id: `notifications.webhooks.${index}.entity_selector`,
              label: `${prefixLabel} entity selector`,
              rowIndex: index,
              domSelector: `[data-setting-field="notifications.webhooks.entity_selector"][data-setting-row-index="${index}"] input`,
            }),
          )
        }
        if (hook.format === 'grafana' || hook.format === 'dynatrace' || hook.has_api_token || hook.api_token?.trim()) {
          const tokenText = formatWebhookTokenState(hook)
          alertsEntries.push({
            id: `notifications.webhooks.${index}.api_token`,
            key: 'notifications.webhooks.api_token',
            rowIndex: index,
            label: `${prefixLabel} token`,
            destinationId: 'notifications',
            destinationTitle: destinationTitle('notifications'),
            domSelector: `[data-setting-field="notifications.webhooks.api_token"][data-setting-row-index="${index}"] input`,
            valueText: tokenText,
            unsaved: !savedHook || tokenText === 'Pending token edit' || formatWebhookTokenState(savedHook) !== tokenText,
            nonDefault: tokenText !== 'Not set',
            sensitive: true,
            canJump: true,
          })
        }
      })
      if (settings.notifications.webhooks.length < savedSettings.notifications.webhooks.length) {
        alertsEntries.push(
          buildPartialRemovalEntry({
            id: 'notifications.webhooks.removed',
            key: 'notifications.webhooks',
            label: 'Removed notification routes',
            destinationId: 'notifications',
            domSelector: '#settings-integrations-panel-notifications [data-setting-add="notifications.webhooks"]',
            currentCount: settings.notifications.webhooks.length,
            savedCount: savedSettings.notifications.webhooks.length,
            singularNoun: 'webhook',
            pluralNoun: 'webhooks',
          }),
        )
      }
    }

    const canJumpToSchedule = input.canManageSystem ?? true
    alertsEntries.push(
      makeEntryFromCatalog('admin_support.enabled', context, { domSelector: '[data-setting-field="admin_support.enabled"] input' }),
      makeEntryFromCatalog('admin_support.dashboard_base_url', context, { domSelector: '[data-setting-field="admin_support.dashboard_base_url"] input' }),
      makeEntryFromCatalog('admin_support.channel_label', context, { domSelector: '[data-setting-field="admin_support.channel_label"] input' }),
      makeEntryFromCatalog('admin_support.guidance', context, { domSelector: '[data-setting-field="admin_support.guidance"] textarea' }),
      makeEntryFromCatalog('admin_support.entra_auth_mode', context, { domSelector: '[data-setting-field="admin_support.entra_auth_mode"] select' }),
      makeEntryFromCatalog('admin_support.tenant_id', context, { domSelector: '[data-setting-field="admin_support.tenant_id"] input' }),
      makeEntryFromCatalog('admin_support.client_id', context, { domSelector: '[data-setting-field="admin_support.client_id"] input' }),
      makeEntryFromCatalog('admin_support.auth_base_url', context, { domSelector: '[data-setting-field="admin_support.auth_base_url"] input' }),
      makeEntryFromCatalog('admin_support.scope', context, { domSelector: '[data-setting-field="admin_support.scope"] input' }),
      makeEntryFromCatalog('admin_support.client_secret_env_var', context, { domSelector: '[data-setting-field="admin_support.client_secret_env_var"] input' }),
      makeEntryFromCatalog('admin_support.stored_client_secret', context, { domSelector: '[data-setting-field="admin_support.stored_client_secret"] input' }),
      makeEntryFromCatalog('admin_support.webhook_url_env_var', context, { domSelector: '[data-setting-field="admin_support.webhook_url_env_var"] input' }),
      makeEntryFromCatalog('admin_support.stored_webhook_url', context, { domSelector: '[data-setting-field="admin_support.stored_webhook_url"] input' }),
      makeEntryFromCatalog('admin_support.allow_agent_requests', context, { domSelector: '[data-setting-field="admin_support.allow_agent_requests"] input' }),
      makeEntryFromCatalog('admin_support.retention_days', context, { domSelector: '[data-setting-field="admin_support.retention_days"] input' }),
      makeEntryFromCatalog('schedule_defaults.approval_policy', context, {
        focusFieldId: 'schedule_defaults.approval_policy',
        canJump: canJumpToSchedule,
      }),
      makeEntryFromCatalog('schedule_defaults.missed_run_policy', context, {
        focusFieldId: 'schedule_defaults.missed_run_policy',
        canJump: canJumpToSchedule,
      }),
      makeEntryFromCatalog('schedule_defaults.blackout_window', context, {
        domSelector: '[data-setting-field="schedule_defaults.blackout_window"] input',
        canJump: canJumpToSchedule,
      }),
      makeEntryFromCatalog('schedule_defaults.availability_window', context, {
        domSelector: '[data-setting-field="schedule_defaults.availability_window"] input',
        canJump: canJumpToSchedule,
      }),
    )
    groups.push({ id: 'alerts-scheduling', title: 'Alerts & Scheduling', entries: alertsEntries })

    // Infrastructure
    const infraEntries: ConfiguredSettingEntry[] = [
      makeEntryFromCatalog('capacity_planning.availability.source', context, { focusFieldId: 'capacity_planning.availability.source' }),
      makeEntryFromCatalog('capacity_planning.availability.configured_available_generators', context, {
        focusFieldId: 'capacity_planning.availability.configured_available_generators',
      }),
      makeEntryFromCatalog('capacity_planning.headroom_pct', context, { focusFieldId: 'capacity_planning.headroom_pct' }),
      makeEntryFromCatalog('capacity_planning.pod_reservations_enabled', context, {
        domSelector: '[data-setting-field="capacity_planning.pod_reservations_enabled"] input',
      }),
      makeEntryFromCatalog('capacity_planning.generator.cpu_cores', context, { focusFieldId: 'capacity_planning.generator.cpu_cores' }),
      makeEntryFromCatalog('capacity_planning.generator.memory_mb', context, { focusFieldId: 'capacity_planning.generator.memory_mb' }),
      makeEntryFromCatalog('capacity_planning.generator.network_mbps', context, { focusFieldId: 'capacity_planning.generator.network_mbps' }),
      makeEntryFromCatalog('capacity_planning.generator.max_vusers', context, { focusFieldId: 'capacity_planning.generator.max_vusers' }),
    ]
    const reservations = settings.capacity_planning.reservations ?? []
    if (reservations.length === 0) {
      const savedCount = savedSettings.capacity_planning.reservations?.length ?? 0
      infraEntries.push({
        id: 'capacity_planning.reservations.summary',
        key: 'capacity_planning.reservations',
        label: 'Standing allocations',
        destinationId: 'allocations',
        destinationTitle: destinationTitle('allocations'),
        domSelector: '[data-testid="capacity-reservations"] > button',
        valueText: '0 allocations',
        savedValueText: savedCount > 0 ? `${savedCount} saved allocation${savedCount === 1 ? '' : 's'}` : undefined,
        unsaved: savedCount !== 0,
        nonDefault: false,
        canJump: true,
      })
    } else {
      reservations.forEach((row, index) => {
        const projectName = input.projects?.find(p => p.id === row.project_id)?.name || row.project_id || 'Unassigned project'
        const poolName = row.pool_id
          ? (input.fleetPools?.find(p => p.id === row.pool_id)?.name || row.pool_id)
          : 'Global envelope'
        const savedRow = savedSettings.capacity_planning.reservations?.[index]
        const savedPoolName = savedRow
          ? (savedRow.pool_id ? (input.fleetPools?.find(p => p.id === savedRow.pool_id)?.name || savedRow.pool_id) : 'Global envelope')
          : undefined
        const genDraft = input.capacityFieldDrafts?.[`capacity_planning.reservations.${index}.reserved_generators`]
        const genText = formatDraftOrNumber(genDraft, row.reserved_generators)
        const savedGenText = savedRow ? formatCatalogNumber(savedRow.reserved_generators) : undefined
        const valueText = genText === 'Blank (invalid)'
          ? `${genText} · ${poolName}`
          : `${genText} gen · ${poolName}`
        const savedText = savedRow && savedGenText && savedPoolName
          ? `${savedGenText} gen · ${savedPoolName}`
          : undefined
        const otherFieldsChanged = !savedRow
          || row.project_id !== savedRow.project_id
          || (row.pool_id || '') !== (savedRow.pool_id || '')
          || (row.starts_at || '') !== (savedRow.starts_at || '')
          || (row.ends_at || '') !== (savedRow.ends_at || '')
        const unsaved = otherFieldsChanged || genText !== savedGenText
        infraEntries.push({
          id: `capacity_planning.reservations.${index}`,
          key: 'capacity_planning.reservations.reserved_generators',
          rowIndex: index,
          label: `Allocation ${index + 1}: ${projectName}`,
          destinationId: 'allocations',
          destinationTitle: destinationTitle('allocations'),
          domSelector: `input[data-setting-field="capacity_planning.reservations.reserved_generators"][data-setting-row-index="${index}"], [data-setting-field="capacity_planning.reservations.reserved_generators"][data-setting-row-index="${index}"] input`,
          valueText,
          savedValueText: unsaved ? savedText : undefined,
          unsaved,
          nonDefault: true,
          canJump: true,
        })
      })
      const savedCount = savedSettings.capacity_planning.reservations?.length ?? 0
      if (reservations.length < savedCount) {
        infraEntries.push(
          buildPartialRemovalEntry({
            id: 'capacity_planning.reservations.removed',
            key: 'capacity_planning.reservations',
            label: 'Removed standing allocations',
            destinationId: 'allocations',
            domSelector: '[data-testid="capacity-reservations"] > button',
            currentCount: reservations.length,
            savedCount,
            singularNoun: 'allocation',
            pluralNoun: 'allocations',
          }),
        )
      }
    }
    groups.push({ id: 'infrastructure', title: 'Infrastructure', entries: infraEntries })

    // Connections
    const connectionEntries: ConfiguredSettingEntry[] = [
      makeEntryFromCatalog('github.enabled', context, { domSelector: '[data-setting-field="github.enabled"] input' }),
      makeEntryFromCatalog('github.client_id', context, { domSelector: '[data-setting-field="github.client_id"] input' }),
      makeEntryFromCatalog('github.client_secret_env_var', context, { domSelector: '[data-setting-field="github.client_secret_env_var"] input' }),
      makeEntryFromCatalog('github.app_id', context, { domSelector: '[data-setting-field="github.app_id"] input' }),
      makeEntryFromCatalog('github.app_slug', context, { domSelector: '[data-setting-field="github.app_slug"] input' }),
      makeEntryFromCatalog('github.app_private_key_env_var', context, { domSelector: '[data-setting-field="github.app_private_key_env_var"] input' }),
      makeEntryFromCatalog('github.app_private_key_file', context, { domSelector: '[data-setting-field="github.app_private_key_file"] input' }),
      makeEntryFromCatalog('github.webhook_secret_env_var', context, { domSelector: '[data-setting-field="github.webhook_secret_env_var"] input' }),
      makeEntryFromCatalog('github.pat_env_var', context, { domSelector: '[data-setting-field="github.pat_env_var"] input' }),
      makeEntryFromCatalog('github.automation_mode', context, { domSelector: '[data-setting-field="github.automation_mode"] select' }),
      makeEntryFromCatalog('github.checks_enabled', context, { domSelector: '[data-setting-field="github.checks_enabled"] input' }),
      makeEntryFromCatalog('github.api_base_url', context, { domSelector: '[data-setting-field="github.api_base_url"] input' }),
      makeEntryFromCatalog('github.web_base_url', context, { domSelector: '[data-setting-field="github.web_base_url"] input' }),
      makeEntryFromCatalog('github.scopes', context, { domSelector: '[data-setting-field="github.scopes"] input' }),
      makeEntryFromCatalog('github.default_repo', context, { domSelector: '[data-setting-field="github.default_repo"] input' }),
      makeEntryFromCatalog('github.default_branch', context, { domSelector: '[data-setting-field="github.default_branch"] input' }),
      makeEntryFromCatalog('github.path_template', context, { domSelector: '[data-setting-field="github.path_template"] input' }),
      makeEntryFromCatalog('github.ca_cert_file', context, { domSelector: '[data-setting-field="github.ca_cert_file"] input' }),
      makeEntryFromCatalog('github.tls_insecure_skip_verify', context, { domSelector: '[data-setting-field="github.tls_insecure_skip_verify"] input' }),
      makeEntryFromCatalog('prometheus.enabled', context, { focusFieldId: 'prometheus.enabled' }),
      makeEntryFromCatalog('prometheus.base_url', context, { focusFieldId: 'prometheus.base_url' }),
      makeEntryFromCatalog('prometheus.timeout_seconds', context, { focusFieldId: 'prometheus.timeout_seconds' }),
      makeEntryFromCatalog('prometheus.bearer_token_env_var', context, { focusFieldId: 'prometheus.bearer_token_env_var' }),
      makeEntryFromCatalog('prometheus.allow_label_values', context, { focusFieldId: 'prometheus.allow_label_values' }),
      makeEntryFromCatalog('opensearch.enabled', context, { focusFieldId: 'opensearch.enabled' }),
      makeEntryFromCatalog('opensearch.base_url', context, { focusFieldId: 'opensearch.base_url' }),
      makeEntryFromCatalog('opensearch.username', context, { focusFieldId: 'opensearch.username' }),
      makeEntryFromCatalog('opensearch.password_env_var', context, { focusFieldId: 'opensearch.password_env_var' }),
      makeEntryFromCatalog('opensearch.bearer_token_env_var', context, { focusFieldId: 'opensearch.bearer_token_env_var' }),
      makeEntryFromCatalog('opensearch.timeout_seconds', context, { focusFieldId: 'opensearch.timeout_seconds' }),
      makeEntryFromCatalog('grafana.enabled', context, { focusFieldId: 'grafana.enabled' }),
      makeEntryFromCatalog('grafana.base_url', context, { focusFieldId: 'grafana.base_url' }),
      makeEntryFromCatalog('grafana.service_account_token_env_var', context, { focusFieldId: 'grafana.service_account_token_env_var' }),
      makeEntryFromCatalog('grafana.timeout_seconds', context, { focusFieldId: 'grafana.timeout_seconds' }),
      makeEntryFromCatalog('powerbi.enabled', context, { domSelector: '[data-setting-field="powerbi.enabled"] input' }),
      makeEntryFromCatalog('powerbi.tenant_id', context, { domSelector: '[data-setting-field="powerbi.tenant_id"] input' }),
      makeEntryFromCatalog('powerbi.client_id', context, { domSelector: '[data-setting-field="powerbi.client_id"] input' }),
      makeEntryFromCatalog('powerbi.client_secret_env_var', context, { domSelector: '[data-setting-field="powerbi.client_secret_env_var"] input' }),
      makeEntryFromCatalog('powerbi.workspace_id', context, { domSelector: '[data-setting-field="powerbi.workspace_id"] input' }),
      makeEntryFromCatalog('powerbi.dataset_name', context, { domSelector: '[data-setting-field="powerbi.dataset_name"] input' }),
      makeEntryFromCatalog('powerbi.auth_base_url', context, { domSelector: '[data-setting-field="powerbi.auth_base_url"] input' }),
      makeEntryFromCatalog('powerbi.api_base_url', context, { domSelector: '[data-setting-field="powerbi.api_base_url"] input' }),
      makeEntryFromCatalog('powerbi.dashboard_base_url', context, { domSelector: '[data-setting-field="powerbi.dashboard_base_url"] input' }),
      makeEntryFromCatalog('powerbi.timeout_seconds', context, { domSelector: '[data-setting-field="powerbi.timeout_seconds"] input' }),
      makeEntryFromCatalog('ai_agent.enabled', context, { domSelector: '[data-setting-field="ai_agent.enabled"] input' }),
      makeEntryFromCatalog('ai_agent.provider', context, { domSelector: '[data-setting-field="ai_agent.provider"] select' }),
      makeEntryFromCatalog('ai_agent.base_url', context, { domSelector: '[data-setting-field="ai_agent.base_url"] input' }),
      makeEntryFromCatalog('ai_agent.model', context, { domSelector: '[data-setting-field="ai_agent.model"] input' }),
      makeEntryFromCatalog('ai_agent.api_key_env_var', context, { domSelector: '[data-setting-field="ai_agent.api_key_env_var"] input' }),
      makeEntryFromCatalog('ai_agent.stored_api_key', context, { domSelector: '[data-setting-field="ai_agent.stored_api_key"] input' }),
      makeEntryFromCatalog('ai_agent.ca_cert_file', context, { domSelector: '[data-setting-field="ai_agent.ca_cert_file"] input' }),
      makeEntryFromCatalog('ai_agent.timeout_seconds', context, { domSelector: '[data-setting-field="ai_agent.timeout_seconds"] input' }),
      makeEntryFromCatalog('ai_agent.max_tokens', context, { domSelector: '[data-setting-field="ai_agent.max_tokens"] input' }),
      makeEntryFromCatalog('ai_agent.temperature', context, { domSelector: '[data-setting-field="ai_agent.temperature"] input' }),
      makeEntryFromCatalog('ai_agent.system_prompt', context, { domSelector: '[data-setting-field="ai_agent.system_prompt"] textarea' }),
    ]
    groups.push({ id: 'connections', title: 'Connections', entries: connectionEntries })

    // Access & Security
    const canJumpToSecurity = input.canManageSystem ?? true
    const securityEntries: ConfiguredSettingEntry[] = [
      makeEntryFromCatalog('auth.mode', context, { focusFieldId: 'auth.mode', canJump: canJumpToSecurity }),
    ]
    if (settings.auth.mode === 'trusted_headers') {
      securityEntries.push(
        makeEntryFromCatalog('auth.trusted_headers.provider_name', context, { focusFieldId: 'auth.trusted_headers.provider_name', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.login_url', context, { focusFieldId: 'auth.login_url', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.trusted_proxy_cidrs', context, { focusFieldId: 'auth.trusted_proxy_cidrs', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.trusted_proxy_secret_env_var', context, { focusFieldId: 'auth.trusted_proxy_secret_env_var', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.trusted_headers.logout_url', context, { focusFieldId: 'auth.trusted_headers.logout_url', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.user_header', context, { focusFieldId: 'auth.user_header', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.name_header', context, { focusFieldId: 'auth.name_header', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.email_header', context, { focusFieldId: 'auth.email_header', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.roles_header', context, { focusFieldId: 'auth.roles_header', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.project_roles_header', context, { focusFieldId: 'auth.project_roles_header', canJump: canJumpToSecurity }),
      )
    } else if (settings.auth.mode === 'oidc') {
      securityEntries.push(
        makeEntryFromCatalog('auth.oidc.provider_name', context, { focusFieldId: 'auth.oidc.provider_name', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.issuer_url', context, { focusFieldId: 'auth.issuer_url', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.client_id', context, { focusFieldId: 'auth.client_id', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.client_secret_env_var', context, { focusFieldId: 'auth.client_secret_env_var', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.redirect_url', context, { focusFieldId: 'auth.redirect_url', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.scopes', context, { focusFieldId: 'auth.scopes', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.roles_claim', context, { focusFieldId: 'auth.roles_claim', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.project_roles_claim', context, { focusFieldId: 'auth.project_roles_claim', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.session_secret_env_var', context, { focusFieldId: 'auth.session_secret_env_var', canJump: canJumpToSecurity }),
        makeEntryFromCatalog('auth.logout_url', context, { focusFieldId: 'auth.logout_url', canJump: canJumpToSecurity }),
      )
    }
    securityEntries.push(
      makeEntryFromCatalog('script_imports.allow_source_secret_migration', context, {
        focusFieldId: 'script_imports.allow_source_secret_migration',
        canJump: canJumpToSecurity,
      }),
    )
    groups.push({ id: 'access-security', title: 'Access & Security', entries: securityEntries })
  }

  const allEntries = groups.flatMap(group => group.entries)
  return {
    groups,
    totalCount: allEntries.length,
    nonDefaultCount: allEntries.filter(entry => entry.nonDefault).length,
    unsavedCount: allEntries.filter(entry => entry.unsaved).length,
    deploymentState,
  }
}

export function filterConfiguredSettingsGroups(
  groups: readonly ConfiguredSettingsGroup[],
  query: string,
  filterMode: ConfiguredFilterMode,
): ConfiguredSettingsGroup[] {
  const words = query.toLowerCase().trim().split(/\s+/).filter(Boolean)

  return groups
    .map(group => {
      const filteredEntries = group.entries.filter(entry => {
        if (filterMode === 'unsaved' && !entry.unsaved) return false
        if (filterMode === 'changed' && !entry.nonDefault && !entry.unsaved) return false
        if (words.length === 0) return true
        const haystack = `${group.title} ${entry.destinationTitle} ${entry.label} ${entry.key} ${entry.valueText}`.toLowerCase()
        return words.every(word => haystack.includes(word))
      })
      return {
        ...group,
        entries: filteredEntries,
      }
    })
    .filter(group => group.entries.length > 0)
}
