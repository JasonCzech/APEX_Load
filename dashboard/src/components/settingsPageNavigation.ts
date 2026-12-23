import type { SettingsValidationIssue } from './settingsPageModel'
import { SETTINGS_DESTINATIONS, settingsDestination, type SettingsDestination } from './settingsNavigation'
import type { SettingsSectionId } from './settingsSectionLayout'

function governanceSubsectionForValidationField(field?: string): 'schedule-defaults' | 'script-imports' | undefined {
  if (field?.startsWith('schedule_defaults.')) return 'schedule-defaults'
  if (field?.startsWith('script_imports.')) return 'script-imports'
  return undefined
}

// Synonyms in the vocabulary admins and LoadRunner Enterprise engineers search with.
const SETTINGS_SEARCH_TERMS: Record<string, string> = {
  preferences: 'theme dark mode light system appearance word wrap editor rows table motion accessibility start page landing',
  platform: 'endpoint concurrency metrics interval runtime downloads desktop proxy',
  authentication: 'login sso oidc saml ldap idp identity provider password session users security',
  retention: 'archive har cleanup storage delete expiration',
  scheduling: 'timezone time zone recurring calendar cron',
  thresholds: 'sla p95 p99 response time error rate auto-stop autostop alert threshold',
  'metric-slas': 'sla service level metric route network latency jitter probe success host cpu memory prometheus dynatrace elastic monitor criteria pass fail verdict default',
  notifications: 'webhook slack teams email mail alert notify',
  'admin-support': 'teams microsoft entra workflow support bug assistance helpdesk triage inbox escalation',
  entitlements: 'license licence edition limits seats',
  roles: 'rbac permissions matrix effective access service account scopes role reference',
  pools: 'load generator lg vuser capacity scale',
  planning: 'load generator lg vuser capacity sizing',
  generators: 'load generator lg host',
  limits: 'quota vuser cap',
  analysis: 'client render evidence telemetry rca root cause',
  'test-data': 'data pool parameter csv dataset',
  'ai-agent': 'llm openai anthropic gemini model assistant companion prompt',
  confluence: 'atlassian wiki data center cloud pat bearer ca cidr report publish',
}

export function matchesSettingsSearch(item: SettingsDestination, query: string): boolean {
  const terms = `${item.group} ${item.title} ${SETTINGS_SEARCH_TERMS[item.id] || ''}`.toLowerCase()
  return query.toLowerCase().trim().split(/\s+/).every(word => terms.includes(word))
}

/** Resolve common personal-setting searches to the actual accessible control. */
export function settingsSearchControl(destinationId: string, query: string): string | undefined {
  if (destinationId !== 'preferences') return undefined
  const value = query.toLowerCase().trim()
  if (/\b(theme|dark|light|appearance)\b/.test(value)) return 'personal-theme'
  if (/\b(wrap|editor)\b/.test(value)) return 'personal-word-wrap'
  if (/\b(rows|table)\b/.test(value)) return 'personal-table-rows'
  if (/\b(motion|accessibility)\b/.test(value)) return 'personal-motion'
  return undefined
}

const VALIDATION_ISSUE_FIELD_MAP: ReadonlyArray<readonly [RegExp, string]> = [
  [/^general\./, 'platform'],
  [/^auth\./, 'authentication'],
  [/^thresholds\./, 'thresholds'],
  [/^metric_slas\./, 'metric-slas'],
  [/^archive_retention\./, 'retention'],
  [/^capacity_planning\.(?:generator\.|headroom_pct$)/, 'planning'],
  [/^capacity_planning\.reservations/, 'allocations'],
  [/^capacity_planning\./, 'capacity'],
  [/^schedule_defaults\./, 'scheduling'],
  [/^script_imports\./, 'imports'],
  [/^github\./, 'github'],
  [/^grafana\./, 'grafana'],
  [/^prometheus\./, 'prometheus'],
  [/^opensearch\./, 'opensearch'],
  [/^powerbi\./, 'powerbi'],
  [/^confluence\./, 'confluence'],
  [/^ai_agent\./, 'ai-agent'],
  [/^admin_support\./, 'admin-support'],
  [/^notifications\./, 'notifications'],
]

const SECTION_DEFAULT_SUBSECTIONS: Partial<Record<SettingsSectionId, string>> = {
  general: 'platform',
  capacity: 'availability',
  projects: 'catalog',
  integrations: 'library',
}

export function destinationForValidationIssue(
  issue: Pick<SettingsValidationIssue, 'section' | 'subsection' | 'field'>,
): SettingsDestination {
  for (const [pattern, destinationId] of VALIDATION_ISSUE_FIELD_MAP) {
    if (issue.field && pattern.test(issue.field)) {
      const matched = settingsDestination(destinationId)
      if (matched) return matched
    }
  }
  const governance = governanceSubsectionForValidationField(issue.field)
  if (governance) {
    const matched = SETTINGS_DESTINATIONS.find(
      item => !item.resource && !item.sharedAssets && item.governance === governance,
    )
    if (matched) return matched
  }
  const resolvedSubsection = issue.subsection || SECTION_DEFAULT_SUBSECTIONS[issue.section]
  const exact = SETTINGS_DESTINATIONS.find(
    item =>
      !item.resource
      && !item.sharedAssets
      && item.scope !== 'browser'
      && item.section === issue.section
      && (!resolvedSubsection || item.subsection === resolvedSubsection),
  )
  if (exact) return exact
  return (
    SETTINGS_DESTINATIONS.find(
      item => !item.resource && !item.sharedAssets && item.scope !== 'browser' && item.section === issue.section,
    ) || settingsDestination('platform') || SETTINGS_DESTINATIONS[0]
  )
}

export type DestinationPersistenceMode = 'immediate' | 'panel' | 'readonly' | 'shared-draft'

const IMMEDIATE_DESTINATIONS = new Set(['preferences'])
const READONLY_DESTINATIONS = new Set(['usage', 'entitlements', 'database', 'roles', 'audit'])
const PANEL_DESTINATIONS = new Set([
  'cloud',
  'clusters',
  'controllers',
  'pools',
  'allocation',
  'generators',
  'elk-capture',
  'dynatrace-capture',
  'prometheus-capture',
  'dashboards',
  'confluence',
  'federation',
  'analysis',
  'analysis-policies',
  'rca-mappings',
])

export function destinationPersistenceMode(id: string): DestinationPersistenceMode {
  if (IMMEDIATE_DESTINATIONS.has(id)) return 'immediate'
  if (READONLY_DESTINATIONS.has(id)) return 'readonly'
  if (PANEL_DESTINATIONS.has(id)) return 'panel'
  return 'shared-draft'
}
