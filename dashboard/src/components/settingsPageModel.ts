// Settings domain model: default settings, generator/OIDC presets, and the
// pure validators + draft/normalize/derive builders for the settings form.
// Extracted from SettingsPage.tsx; no React or component-state dependencies.

import type {
  CapacityReservation,
  DashboardSystemSettings,
  GitHubProjectPolicy,
  PoolProjectQuota,
	ProjectSettings,
  RedactionRule,
  SystemInventoryResponse,
} from '../types'
import type { FleetPool } from '../types/fleet'
import type { DashboardAuthSettings } from '../types/auth'
import {
  normalizeDashboardAuthMode,
  normalizeProjectRedactionRules,
  parseOptionalNumber,
  parseOptionalWholeNumber,
  validateAuthURL,
  type DraftRedactionRule,
} from './settingsPageFormatters'
import type { CapacitySettingsSubsectionId, SettingsSectionId } from './settingsSectionLayout'
import { validateMetricSlaDefaults } from './metricSlaModel'

export type AIAgentProviderId = 'openai_compatible' | 'anthropic' | 'gemini'

const entraAuthorityHosts = {
  public: 'login.microsoftonline.com',
  usgov: 'login.microsoftonline.us',
  china: 'login.partner.microsoftonline.cn',
}

function canonicalEntraGUID(value?: string): string {
  const guid = value?.trim().toLowerCase() || ''
  return /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(guid) && guid !== '00000000-0000-0000-0000-000000000000' ? guid : ''
}

export function deriveEntraIssuer(tenantID?: string, cloud: DashboardAuthSettings['entra_cloud'] = 'public'): string {
  const tenant = canonicalEntraGUID(tenantID)
  const host = entraAuthorityHosts[cloud]
  return tenant && host ? `https://${host}/${tenant}/v2.0` : ''
}

export const AI_AGENT_DEFAULT_BASE_URLS: Record<AIAgentProviderId, string> = {
  openai_compatible: 'https://api.openai.com/v1',
  anthropic: 'https://api.anthropic.com/v1',
  gemini: 'https://generativelanguage.googleapis.com/v1beta',
}

export function normalizeAIAgentProviderId(provider?: string): string {
  const normalized = (provider ?? 'openai_compatible').trim().toLowerCase().replace(/-/g, '_')
  return normalized || 'openai_compatible'
}

export function defaultAIAgentBaseUrlForProvider(provider?: string): string {
  const normalized = normalizeAIAgentProviderId(provider)
  if (normalized === 'anthropic') return AI_AGENT_DEFAULT_BASE_URLS.anthropic
  if (normalized === 'gemini') return AI_AGENT_DEFAULT_BASE_URLS.gemini
  return AI_AGENT_DEFAULT_BASE_URLS.openai_compatible
}

export const DEFAULT_SETTINGS: DashboardSystemSettings = {
  general: {
    api_endpoint: ':8080',
    max_concurrent_tests: 10,
    metrics_interval_seconds: 1,
    usage_snapshot_interval_seconds: 0,
  },
  thresholds: {
    max_error_rate_pct: undefined,
    max_p99_latency_ms: undefined,
    p99_latency_stop_consecutive_samples: undefined,
    max_avg_server_processing_ms: undefined,
    max_avg_transfer_ms: undefined,
    max_telemetry_sample_age_ms: 2000,
    max_telemetry_generator_lag_ms: 500,
    max_telemetry_transport_lag_ms: 500,
    max_telemetry_controller_fanout_ms: 500,
    max_telemetry_browser_render_lag_ms: 500,
    fleet_constrained_available_slots: undefined,
    fleet_saturated_available_slots: undefined,
  },
  capacity_planning: {
    headroom_pct: 20,
    generator: {
      cpu_cores: 4,
      memory_mb: 8192,
      network_mbps: 1000,
      max_vusers: 10000,
    },
    availability: {
      source: 'configured',
      configured_available_generators: 1,
    },
    reservations: [],
  },
  archive_retention: {
    enabled: false,
    default_retention_days: 90,
    har_retention_days: 7,
    device_evidence_retention_days: 7,
    har_artifact_dir: '',
    policies: [],
  },
  schedule_defaults: {
    approval_policy: 'auto',
    missed_run_policy: 'skip',
    blackout_start_time: '',
    blackout_end_time: '',
    availability_start_time: '',
    availability_end_time: '',
  },
  notifications: {
    webhooks: [],
  },
  auth: {
    mode: 'dev',
    provider_name: '',
    login_url: '',
    logout_url: '',
    issuer_url: '',
    client_id: '',
    client_secret_env_var: 'APEXLOAD_OIDC_CLIENT_SECRET',
    redirect_url: '',
    scopes: ['openid', 'profile', 'email'],
    roles_claim: 'roles',
    project_roles_claim: 'project_roles',
    session_secret_env_var: 'APEXLOAD_AUTH_SESSION_SECRET',
    trusted_proxy_cidrs: [],
    trusted_proxy_secret_env_var: '',
    user_header: 'X-Auth-Request-User',
    name_header: 'X-Auth-Request-Name',
    email_header: 'X-Auth-Request-Email',
    roles_header: 'X-APEXLoad-Roles',
    project_roles_header: 'X-APEXLoad-Project-Roles',
  },
  github: {
    enabled: false,
    client_id: '',
    client_secret_env_var: 'APEXLOAD_GITHUB_CLIENT_SECRET',
    app_id: 0,
    app_slug: '',
    app_private_key_env_var: 'APEXLOAD_GITHUB_APP_PRIVATE_KEY',
    app_private_key_file: '',
    webhook_secret_env_var: 'APEXLOAD_GITHUB_WEBHOOK_SECRET',
    pat_env_var: '',
    automation_mode: 'app_oauth_pat',
    checks_enabled: false,
    api_base_url: 'https://api.github.com',
    web_base_url: 'https://github.com',
    ca_cert_file: '',
    tls_insecure_skip_verify: false,
    scopes: ['repo'],
    default_repo: '',
    default_branch: 'main',
    path_template: 'apexload/scripts/{project}/{ref_key}.json',
  },
  prometheus: {
    enabled: false,
    base_url: '',
    timeout_seconds: 5,
    bearer_token_env_var: '',
    allow_label_values: false,
  },
  grafana: {
    enabled: false,
    base_url: '',
    service_account_token_env_var: '',
    timeout_seconds: 10,
  },
  powerbi: {
    enabled: false,
    tenant_id: '',
    client_id: '',
    client_secret_env_var: '',
    workspace_id: '',
    dataset_name: '',
    auth_base_url: '',
    api_base_url: '',
    scope: '',
    timeout_seconds: 30,
  },
  confluence: {
    enabled: true,
    allow_data_center: true,
    allow_cloud: true,
    allowed_hosts: [],
    approved_private_cidrs: [],
    ca_cert_file: '',
    ca_cert_pem: '',
    public_base_url: '',
    timeout_seconds: 30,
    max_attachment_mb: 15,
    allow_html_attachments: true,
  },
  ai_agent: {
    enabled: false,
    provider: 'openai_compatible',
    base_url: 'https://api.openai.com/v1',
    model: '',
    api_key_env_var: '',
    ca_cert_file: '',
    system_prompt: '',
    timeout_seconds: 30,
    max_tokens: 2048,
  },
  admin_support: {
    enabled: false,
    channel_label: '',
    guidance: '',
    dashboard_base_url: '',
    entra_auth_mode: 'client_secret',
    tenant_id: '',
    client_id: '',
    auth_base_url: 'https://login.microsoftonline.com',
    scope: 'https://service.flow.microsoft.com/.default',
    client_secret_env_var: '',
    webhook_url_env_var: '',
    allow_agent_requests: false,
    retention_days: 30,
  },
  client_app: {
    availability: 'disabled',
  },
  client_downloads: {
    enabled: true,
  },
  script_imports: {
    allow_source_secret_migration: false,
    allow_retained_credential_transport_edits: false,
  },
  metric_slas: { defaults: [] },
}

export const GENERATOR_PRESETS = [
  { id: 'local', label: 'Local', cpu_cores: 2, memory_mb: 4096, network_mbps: 250, max_vusers: 1000 },
  { id: 'standard', label: 'Standard Pod', cpu_cores: 4, memory_mb: 8192, network_mbps: 1000, max_vusers: 10000 },
  { id: 'large', label: 'Large Pod', cpu_cores: 8, memory_mb: 16384, network_mbps: 2500, max_vusers: 20000 },
] as const

export const OIDC_PROVIDER_PRESETS = [
  {
    id: 'entra',
    label: 'Microsoft Entra ID OIDC',
    provider_name: 'Microsoft Entra ID',
    scopes: ['openid', 'profile', 'email'],
    roles_claim: 'roles',
    project_roles_claim: 'project_roles',
    client_secret_env_var: 'APEXLOAD_ENTRA_CLIENT_SECRET',
    session_secret_env_var: 'APEXLOAD_AUTH_SESSION_SECRET',
    logout_url: '/?signed_out=1',
    description: 'Maps Microsoft Entra security groups and app roles to APEX Load access.',
  },
  {
    id: 'generic',
    label: 'Generic OIDC',
    provider_name: 'OIDC Provider',
    scopes: ['openid', 'profile', 'email'],
    roles_claim: 'roles',
    project_roles_claim: 'project_roles',
    client_secret_env_var: 'APEXLOAD_OIDC_CLIENT_SECRET',
    session_secret_env_var: 'APEXLOAD_AUTH_SESSION_SECRET',
    logout_url: '/',
    description: 'Keeps the standard OIDC scope and claim contract for any compliant issuer.',
  },
] as const

type NotificationWebhook = DashboardSystemSettings['notifications']['webhooks'][number]

export function containsRedactedWebhookUrlPlaceholder(rawUrl: string): boolean {
  const hasPlaceholder = (candidate: string) => /\[redacted(?:-url)?\]/i.test(candidate)
  if (hasPlaceholder(rawUrl)) return true
  try {
    return hasPlaceholder(decodeURIComponent(rawUrl))
  } catch {
    return /(?:%5b|\[)redacted(?:-url)?(?:%5d|\])/i.test(rawUrl)
  }
}

export function updateNotificationWebhookDraft(
  webhook: NotificationWebhook,
  updates: Partial<NotificationWebhook>,
): NotificationWebhook {
  const endpointChanged = (
    ('url' in updates && updates.url !== webhook.url)
    || ('format' in updates && updates.format !== webhook.format)
  )
  const next = { ...webhook, ...updates }
  if ('url' in updates && updates.url !== webhook.url && !('url_redacted' in updates)) {
    delete next.url_redacted
  } else if (!next.url_redacted) {
    delete next.url_redacted
  }
  next.api_token = next.api_token || ''
  if (endpointChanged && webhook.has_api_token && !next.api_token?.trim()) {
    // A write-only token is scoped to the destination it was saved with. Once
    // that destination changes, retaining the opaque marker would falsely tell
    // validation that the new endpoint has credentials.
    next.has_api_token = false
  }
  return next
}



export function validateProjectDraft(name: string, rules: DraftRedactionRule[]): string {
  if (!name.trim()) {
    return 'Project name is required.'
  }

  for (let index = 0; index < rules.length; index += 1) {
    const rule = rules[index]
    const isBlank = !rule.name.trim() && !rule.pattern.trim() && !rule.replacement.trim()
    if (isBlank) {
      continue
    }
    if (!rule.pattern.trim()) {
      return `Redaction rule ${index + 1} needs a regex pattern.`
    }
  }

  return ''
}

export function buildProjectSettingsDraft(
  rules: DraftRedactionRule[],
  maxConcurrentTests: string,
  maxVUsers: string,
  maxVUsersPerTest: string,
  maxTestDurationMinutes: string,
  github?: GitHubProjectPolicy,
  // Per-pool quotas are edited via a dedicated card, not this governance form;
  // they are passed through here so saving the governance defaults never drops
  // quotas that were set elsewhere.
  poolQuotas?: Record<string, PoolProjectQuota>,
	features?: ProjectSettings['features'],
) {
  const settings: {
    redaction_rules?: RedactionRule[]
    max_concurrent_tests?: number
    max_vusers?: number
    max_vusers_per_test?: number
    max_test_duration_minutes?: number
    github?: GitHubProjectPolicy
    pool_quotas?: Record<string, PoolProjectQuota>
	features?: ProjectSettings['features']
  } = {
    redaction_rules: normalizeProjectRedactionRules(rules),
  }
  if (poolQuotas && Object.keys(poolQuotas).length > 0) {
    settings.pool_quotas = poolQuotas
  }
	if (features && Object.values(features).some(Boolean)) {
		settings.features = { ...features }
	}
  const parsedConcurrent = parseOptionalWholeNumber(maxConcurrentTests)
  if (parsedConcurrent !== undefined) {
    settings.max_concurrent_tests = parsedConcurrent
  }
  const parsedVUsers = parseOptionalWholeNumber(maxVUsers)
  if (parsedVUsers !== undefined) {
    settings.max_vusers = parsedVUsers
  }
  const parsedVUsersPerTest = parseOptionalWholeNumber(maxVUsersPerTest)
  if (parsedVUsersPerTest !== undefined) {
    settings.max_vusers_per_test = parsedVUsersPerTest
  }
  const parsedDuration = parseOptionalWholeNumber(maxTestDurationMinutes)
  if (parsedDuration !== undefined) {
    settings.max_test_duration_minutes = parsedDuration
  }
  if (github) {
    settings.github = github
  }
  return settings
}

export function splitListDraft(value: string): string[] {
  return value.split(',').map(item => item.trim()).filter(Boolean)
}

// projectGitHubDraftFromPolicy is the normalized GitHub policy the project form
// holds for a given saved policy — it must mirror loadProjectGitHubDraft +
// buildProjectGitHubDraft in SettingsPage. The unsaved-changes baseline uses it so
// the comparison is symmetric with the live draft (which always builds a full
// object); otherwise a project with no/partial GitHub policy reads as permanently
// dirty, leaving the governance Save button stuck enabled.
export function projectGitHubDraftFromPolicy(policy?: GitHubProjectPolicy): GitHubProjectPolicy {
  return {
    enabled: Boolean(policy?.enabled),
    allowed_repos: splitListDraft((policy?.allowed_repos || []).join(', ')),
    allowed_branches: splitListDraft((policy?.allowed_branches || []).join(', ')),
    path_template: (policy?.path_template || '').trim(),
    require_pull_request: policy?.require_pull_request ?? true,
    allow_direct_commit: Boolean(policy?.allow_direct_commit),
    allow_import: policy?.allow_import ?? true,
    allow_push: policy?.allow_push ?? true,
    bulk_sync_enabled: Boolean(policy?.bulk_sync_enabled),
    auto_sync_enabled: Boolean(policy?.auto_sync_enabled),
    checks_enabled: Boolean(policy?.checks_enabled),
    app_installation_id: policy?.app_installation_id ? Number(policy.app_installation_id) : undefined,
    default_repo: (policy?.default_repo || '').trim(),
    default_branch: (policy?.default_branch || '').trim(),
    default_sync_directory: (policy?.default_sync_directory || '').trim(),
    automation_identity: (policy?.automation_identity || '').trim(),
    // GitHub Actions authorization is not edited by this source-sync form, but
    // it is passed through by buildProjectGitHubDraft. Keep it in the baseline
    // too, otherwise a project with an Actions policy is permanently reported
    // as dirty as soon as Settings loads.
    actions: policy?.actions,
  }
}

export function validateProjectQuotaField(label: string, value: string): string {
  const trimmed = value.trim()
  if (!trimmed) return ''
  const parsed = Number(trimmed)
  if (!Number.isInteger(parsed) || parsed < 0) {
    return `${label} must be an integer greater than or equal to 0.`
  }
  return ''
}

export function validateOptionalPositiveInteger(label: string, value: string): string {
  const trimmed = value.trim()
  if (!trimmed) return ''
  const parsed = Number(trimmed)
  if (!Number.isInteger(parsed) || parsed <= 0) {
    return `${label} must be a positive integer.`
  }
  return ''
}

export function isClockTime(value: string): boolean {
  if (!value.trim()) return true
  return /^([01]\d|2[0-3]):[0-5]\d$/.test(value.trim())
}

export function validateScheduleWindowPair(label: string, start?: string, end?: string): string {
  const startValue = (start || '').trim()
  const endValue = (end || '').trim()
  if (Boolean(startValue) !== Boolean(endValue)) {
    return `${label} window requires both start and end times.`
  }
  if (!isClockTime(startValue) || !isClockTime(endValue)) {
    return `${label} window times must use HH:MM.`
  }
  return ''
}

export interface SettingsValidationIssue {
  section: SettingsSectionId
  subsection?: string
  field?: string
  message: string
}

// Mirrors trustedProxyGateConfigured() in pkg/api/auth_resolution.go, including
// its trim-per-CIDR semantics.
export function trustedProxyGateConfigured(auth: DashboardSystemSettings['auth']): boolean {
  return (auth.trusted_proxy_cidrs ?? []).some(cidr => cidr.trim() !== '')
    || Boolean(auth.trusted_proxy_secret_env_var?.trim())
}

// Posture the controller actually booted/serves with, latched from every server
// settings payload (see normalizeDashboardSystemSettings).
//
// The trusted-proxy-gate requirement is production-only on the server: it is a
// hard boot failure under APEXLOAD_ENV=production (pkg/api/server.go
// enforceAuthPosture) and only a slog.Warn plus "legacy behavior" pass-through
// otherwise (enforceTrustedProxyGate, pkg/api/auth_resolution.go). A controller
// that is serving settings while its *saved* auth is trusted_headers with no
// gate therefore proves it is not running in production. Grandfathering that
// saved posture keeps the page-global save block (canSave in SettingsPage is
// gated on the whole issue list) from stranding such an install on unrelated
// settings, whose only escape would be configuring a proxy gate that then
// rejects every request not matching it — a self-inflicted lockout.
let serverAuthPostureUngatedTrustedHeaders = false

export function noteServerAuthPosture(auth?: DashboardSystemSettings['auth']): void {
  serverAuthPostureUngatedTrustedHeaders = !!auth
    && normalizeDashboardAuthMode(auth.mode) === 'trusted_headers'
    && !trustedProxyGateConfigured(auth)
}

export type TelemetryBudgetKey =
  | 'max_telemetry_sample_age_ms'
  | 'max_telemetry_generator_lag_ms'
  | 'max_telemetry_transport_lag_ms'
  | 'max_telemetry_controller_fanout_ms'
  | 'max_telemetry_browser_render_lag_ms'

export const TELEMETRY_BUDGET_LABELS: Record<TelemetryBudgetKey, string> = {
  max_telemetry_sample_age_ms: 'Max telemetry sample age',
  max_telemetry_generator_lag_ms: 'Max generator lag',
  max_telemetry_transport_lag_ms: 'Max transport lag',
  max_telemetry_controller_fanout_ms: 'Max controller fan-out',
  max_telemetry_browser_render_lag_ms: 'Max browser render lag',
}

// Derived from DEFAULT_SETTINGS so reset affordances cannot drift from the
// backend defaults mirrored there.
export const TELEMETRY_BUDGET_DEFAULTS: Record<TelemetryBudgetKey, number> = {
  max_telemetry_sample_age_ms: DEFAULT_SETTINGS.thresholds.max_telemetry_sample_age_ms ?? 2000,
  max_telemetry_generator_lag_ms: DEFAULT_SETTINGS.thresholds.max_telemetry_generator_lag_ms ?? 500,
  max_telemetry_transport_lag_ms: DEFAULT_SETTINGS.thresholds.max_telemetry_transport_lag_ms ?? 500,
  max_telemetry_controller_fanout_ms: DEFAULT_SETTINGS.thresholds.max_telemetry_controller_fanout_ms ?? 500,
  max_telemetry_browser_render_lag_ms: DEFAULT_SETTINGS.thresholds.max_telemetry_browser_render_lag_ms ?? 500,
}

/** Mirrors validatePhaseLatencyThresholds in pkg/api/phase_thresholds.go. */
export const MAX_PHASE_LATENCY_RULES = 20
const PHASE_LATENCY_PHASES = ['dns', 'connect', 'tls', 'server', 'download']
const PHASE_LATENCY_PERCENTILES = [50, 90, 95, 99]

export function validatePhaseLatencyRules(rules: DashboardSystemSettings['thresholds']['phase_latency']): Array<{ field: string; message: string }> {
  const issues: Array<{ field: string; message: string }> = []
  if (!rules?.length) return issues
  if (rules.length > MAX_PHASE_LATENCY_RULES) {
    issues.push({ field: 'thresholds.phase_latency', message: `Phase latency rules are limited to ${MAX_PHASE_LATENCY_RULES}.` })
  }
  const seen = new Set<string>()
  rules.forEach((rule, index) => {
    const field = `thresholds.phase_latency.${index}`
    const name = `Phase rule ${index + 1}`
    if (!PHASE_LATENCY_PHASES.includes(rule.phase)) issues.push({ field: `${field}.phase`, message: `${name}: choose a phase.` })
    if (!PHASE_LATENCY_PERCENTILES.includes(rule.percentile)) issues.push({ field: `${field}.percentile`, message: `${name}: percentile must be P50, P90, P95 or P99.` })
    if (typeof rule.max_ms !== 'number' || !Number.isFinite(rule.max_ms) || rule.max_ms <= 0) issues.push({ field: `${field}.max_ms`, message: `${name}: max latency must be greater than 0 ms.` })
    if (rule.stop_consecutive_samples !== undefined && (!Number.isInteger(rule.stop_consecutive_samples) || rule.stop_consecutive_samples < 0)) {
      issues.push({ field: `${field}.stop_consecutive_samples`, message: `${name}: stop samples must be an integer >= 0.` })
    }
    const key = `${rule.phase}:${rule.percentile}`
    if (seen.has(key)) issues.push({ field: `${field}.phase`, message: `${name}: another rule already judges this phase and percentile.` })
    seen.add(key)
  })
  return issues
}

export function validateSettings(settings: DashboardSystemSettings): string[] {
  return validateSettingsDetailed(settings).map(issue => issue.message)
}

export function settingsIssuesBySection(issues: SettingsValidationIssue[]): Partial<Record<SettingsSectionId, SettingsValidationIssue[]>> {
  const bySection: Partial<Record<SettingsSectionId, SettingsValidationIssue[]>> = {}
  issues.forEach(issue => {
    const list = bySection[issue.section] ?? []
    list.push(issue)
    bySection[issue.section] = list
  })
  return bySection
}

export function settingsIssuesForDestination(issues: SettingsValidationIssue[], destination: { section: string; subsection?: string; governance?: string; scope?: string; resource?: string; sharedAssets?: string }): SettingsValidationIssue[] {
  if (destination.scope === 'browser' || destination.resource || destination.sharedAssets) return []
  return issues.filter(issue => {
    if (issue.section !== destination.section) return false
    if (issue.subsection && destination.subsection && issue.subsection !== destination.subsection) return false
    if (destination.governance) {
      const governance = issue.field?.startsWith('schedule_defaults.')
        ? 'schedule-defaults'
        : issue.field?.startsWith('script_imports.')
          ? 'script-imports'
          : undefined
      if (governance !== destination.governance) return false
    }
    return true
  })
}

export function settingsIssuesForField(issues: SettingsValidationIssue[], field: string): string[] {
  return issues.filter(issue => issue.field === field).map(issue => issue.message)
}

export interface ReservationUsageSummary {
  reserved: number
  configured: number
  free: number
  overbooked: boolean
}

// Counts only always-active global reservations, mirroring the backend rule:
// pool-scoped rows are bounded by their pool envelope, and time-windowed rows
// may legitimately oversubscribe across non-overlapping windows.
export function reservationUsageSummary(settings: DashboardSystemSettings): ReservationUsageSummary {
  const configured = settings.capacity_planning.availability.configured_available_generators
  const reserved = (settings.capacity_planning.reservations ?? []).reduce((total, reservation) => {
    if ((reservation.pool_id ?? '').trim()) return total
    if (!reservation.project_id.trim() || reservation.reserved_generators <= 0) return total
    if (reservation.starts_at || reservation.ends_at) return total
    return total + reservation.reserved_generators
  }, 0)
  return { reserved, configured, free: Math.max(0, configured - reserved), overbooked: reserved > configured }
}

// Pool existence can only be checked against a loaded fleet-pool list; pass
// null when the fleet API is unavailable to skip the check entirely.
export function reservationPoolIssues(reservations: CapacityReservation[] | undefined, pools: FleetPool[] | null): SettingsValidationIssue[] {
  if (!pools) return []
  const known = new Set(pools.map(pool => pool.id))
  const issues: SettingsValidationIssue[] = []
  ;(reservations ?? []).forEach((reservation, index) => {
    const poolID = (reservation.pool_id ?? '').trim()
    if (!poolID || known.has(poolID)) return
    issues.push({
      section: 'capacity',
      subsection: 'reservations',
      field: `capacity_planning.reservations.${index}.pool_id`,
      message: `Reservation ${index + 1} references an unknown fleet pool.`,
    })
  })
  return issues
}

const CAPACITY_DRAFT_FIELDS: Record<string, { label: string; section: SettingsSectionId; subsection?: string }> = {
  'general.max_concurrent_tests': { label: 'Max concurrent tests', section: 'general', subsection: 'platform' },
  'general.metrics_interval_seconds': { label: 'Metrics Interval (seconds)', section: 'general', subsection: 'platform' },
  'general.usage_snapshot_interval_seconds': { label: 'Usage Snapshot Cadence (seconds)', section: 'general', subsection: 'platform' },
  'auth.session_max_age_seconds': { label: 'Session lifetime (seconds)', section: 'general', subsection: 'authentication' },
  'auth.graph_sync_interval_seconds': { label: 'Graph refresh interval (seconds)', section: 'general', subsection: 'authentication' },
  'capacity_planning.headroom_pct': { label: 'Headroom (%)', section: 'capacity', subsection: 'generator' },
  'capacity_planning.generator.cpu_cores': { label: 'Generator CPU (cores)', section: 'capacity', subsection: 'generator' },
  'capacity_planning.generator.memory_mb': { label: 'Generator memory (MB)', section: 'capacity', subsection: 'generator' },
  'capacity_planning.generator.network_mbps': { label: 'Generator network (Mbps)', section: 'capacity', subsection: 'generator' },
  'capacity_planning.generator.max_vusers': { label: 'Generator max VUsers', section: 'capacity', subsection: 'generator' },
  'capacity_planning.availability.configured_available_generators': { label: 'Configured available generators', section: 'capacity', subsection: 'availability' },
  'archive_retention.default_retention_days': { label: 'Default retention days', section: 'capacity', subsection: 'retention' },
  'archive_retention.har_retention_days': { label: 'HAR retention days', section: 'capacity', subsection: 'retention' },
  'archive_retention.device_evidence_retention_days': { label: 'Device evidence retention days', section: 'capacity', subsection: 'retention' },
  'prometheus.timeout_seconds': { label: 'Prometheus timeout (seconds)', section: 'integrations', subsection: 'prometheus' },
  'opensearch.timeout_seconds': { label: 'OpenSearch timeout (seconds)', section: 'integrations', subsection: 'opensearch' },
  'grafana.timeout_seconds': { label: 'Grafana timeout (seconds)', section: 'integrations', subsection: 'grafana' },
}

// Blank or non-numeric drafts for integer/number inputs block saving instead
// of silently snapping the stored value to 0 while the admin is mid-edit.
export function capacityDraftIssues(drafts: Record<string, string>): SettingsValidationIssue[] {
  const issues: SettingsValidationIssue[] = []
  Object.entries(drafts).forEach(([field, draft]) => {
    if (parseOptionalNumber(draft) !== undefined) return
    // Blank means the admin cleared the field; anything else is visible text
    // that failed to parse, which deserves the more accurate message.
    const problem = draft.trim() === '' ? 'is required.' : 'must be a number.'
    const known = CAPACITY_DRAFT_FIELDS[field]
    const reservationMatch = field.match(/^capacity_planning\.reservations\.(\d+)\.reserved_generators$/)
    if (known) {
      issues.push({ section: known.section, subsection: known.subsection, field, message: `${known.label} ${problem}` })
    } else if (reservationMatch) {
      issues.push({ section: 'capacity', subsection: 'reservations', field, message: `Reservation ${Number(reservationMatch[1]) + 1} reserved generators ${problem}` })
    } else {
      issues.push({ section: 'capacity', field, message: `A numeric setting ${problem}` })
    }
  })
  return issues
}

/** Drops keys under `prefix<removedIndex>(.*)` and shifts higher row indices down by one. */
export function shiftIndexedRecordOnRemove<T>(
  record: Record<string, T>,
  prefix: string,
  removedIndex: number,
): Record<string, T> {
  let changed = false
  const next: Record<string, T> = {}
  for (const [key, value] of Object.entries(record)) {
    if (!key.startsWith(prefix)) {
      next[key] = value
      continue
    }
    const rest = key.slice(prefix.length)
    const dot = rest.indexOf('.')
    const indexText = dot === -1 ? rest : rest.slice(0, dot)
    if (!/^\d+$/.test(indexText)) {
      next[key] = value
      continue
    }
    const rowIndex = Number(indexText)
    const suffix = dot === -1 ? '' : rest.slice(dot)
    if (rowIndex === removedIndex) {
      changed = true
      continue
    }
    if (rowIndex > removedIndex) {
      next[`${prefix}${rowIndex - 1}${suffix}`] = value
      changed = true
      continue
    }
    next[key] = value
  }
  return changed ? next : record
}

export interface SettingsSaveErrorGuidance {
  message: string
  focusSection?: SettingsSectionId
  focusCapacitySubsection?: CapacitySettingsSubsectionId
  offerReload?: boolean
}

// Maps backend save rejections to actionable guidance and, where the rejection
// belongs to one tab, which section/subsection to focus.
export function describeSettingsSaveError(status: number | undefined, message: string): SettingsSaveErrorGuidance {
  if (status === 409 || status === 412 || status === 428) {
    return {
      message: 'Settings changed in another session. Reload settings and re-apply your edits.',
      offerReload: true,
    }
  }
  if (message.includes('reservations cannot exceed configured available generators')) {
    return {
      message: 'Save rejected: always-active reservations exceed the configured available generators. Lower a reservation or raise Configured Available Generators.',
      focusSection: 'capacity',
      focusCapacitySubsection: 'reservations',
    }
  }
  if (message.includes('references unknown fleet pool')) {
    return {
      message: `Save rejected: ${message}. Pick an existing fleet pool for the reservation or clear its pool to reserve from the global envelope.`,
      focusSection: 'capacity',
      focusCapacitySubsection: 'reservations',
    }
  }
  if (message.includes('capacity_planning update rejected')) {
    return {
      message: `Save rejected: ${message}. Approved capacity timeslots reserve part of the envelope, so adjust reservations or the configured generator count.`,
      focusSection: 'capacity',
      focusCapacitySubsection: 'reservations',
    }
  }
  return { message }
}

export function validateSettingsDetailed(settings: DashboardSystemSettings): SettingsValidationIssue[] {
  const issues: SettingsValidationIssue[] = []
  const push = (section: SettingsSectionId, subsection: string | undefined, field: string | undefined, message: string) => {
    issues.push({ section, subsection, field, message })
  }
  if (!settings.general.api_endpoint.trim()) {
    push('general', 'platform', 'general.api_endpoint', 'API endpoint is required.')
  }
  if (!Number.isInteger(settings.general.max_concurrent_tests) || settings.general.max_concurrent_tests < 1) {
    push('general', 'platform', 'general.max_concurrent_tests', 'Max concurrent tests must be an integer >= 1.')
  }
  if (!Number.isInteger(settings.general.metrics_interval_seconds) || settings.general.metrics_interval_seconds < 1) {
    push('general', 'platform', 'general.metrics_interval_seconds', 'Metrics interval must be an integer >= 1 second.')
  }
  if (settings.general.usage_snapshot_interval_seconds !== undefined && (!Number.isInteger(settings.general.usage_snapshot_interval_seconds) || settings.general.usage_snapshot_interval_seconds < 0)) {
    push('general', 'platform', 'general.usage_snapshot_interval_seconds', 'Usage snapshot interval must be an integer >= 0 seconds.')
  }
  if (settings.thresholds.max_error_rate_pct !== undefined) {
    if (settings.thresholds.max_error_rate_pct < 0 || settings.thresholds.max_error_rate_pct > 100) {
      push('thresholds', undefined, 'thresholds.max_error_rate_pct', 'Max error rate must be between 0 and 100%.')
    }
  }
  if (settings.thresholds.max_p99_latency_ms !== undefined && settings.thresholds.max_p99_latency_ms <= 0) {
    push('thresholds', undefined, 'thresholds.max_p99_latency_ms', 'Max P99 latency must be greater than 0 ms.')
  }
  if (settings.thresholds.p99_latency_stop_consecutive_samples !== undefined) {
    if (!Number.isInteger(settings.thresholds.p99_latency_stop_consecutive_samples) || settings.thresholds.p99_latency_stop_consecutive_samples < 0) {
      push('thresholds', undefined, 'thresholds.p99_latency_stop_consecutive_samples', 'P99 stop samples must be an integer >= 0.')
    } else if (settings.thresholds.p99_latency_stop_consecutive_samples > 0 && settings.thresholds.max_p99_latency_ms === undefined) {
      // Mirrors the backend write rule: the stop counter needs a P99 level.
      push('thresholds', undefined, 'thresholds.p99_latency_stop_consecutive_samples', 'P99 stop samples requires Max Response Time (P99) to be set.')
    }
  }
  validatePhaseLatencyRules(settings.thresholds.phase_latency).forEach(issue => push('thresholds', undefined, issue.field, issue.message))
  validateMetricSlaDefaults(settings.metric_slas?.defaults).forEach(issue => push('metric-slas', undefined, issue.field, issue.message))
  if (settings.thresholds.max_avg_server_processing_ms !== undefined && settings.thresholds.max_avg_server_processing_ms <= 0) {
    push('thresholds', undefined, 'thresholds.max_avg_server_processing_ms', 'Max average server processing must be greater than 0 ms.')
  }
  if (settings.thresholds.max_avg_transfer_ms !== undefined && settings.thresholds.max_avg_transfer_ms <= 0) {
    push('thresholds', undefined, 'thresholds.max_avg_transfer_ms', 'Max average transfer time must be greater than 0 ms.')
  }
  // Telemetry budgets are always enforced server-side: a cleared input would
  // silently come back refilled with the default on save, so require an
  // explicit value. 0 is the documented explicit-disable.
  ;(Object.keys(TELEMETRY_BUDGET_DEFAULTS) as TelemetryBudgetKey[]).forEach(key => {
    const value = settings.thresholds[key]
    if (value === undefined) {
      push('thresholds', undefined, `thresholds.${key}`, `${TELEMETRY_BUDGET_LABELS[key]} is always enforced. Enter a value, 0 to disable, or reset to the default (${TELEMETRY_BUDGET_DEFAULTS[key]} ms).`)
      return
    }
    if (value < 0) {
      push('thresholds', undefined, `thresholds.${key}`, `${TELEMETRY_BUDGET_LABELS[key]} must be >= 0 ms (0 disables this budget).`)
    }
  })
  if (settings.thresholds.fleet_constrained_available_slots !== undefined && (!Number.isInteger(settings.thresholds.fleet_constrained_available_slots) || settings.thresholds.fleet_constrained_available_slots < 0)) {
    push('thresholds', undefined, 'thresholds.fleet_constrained_available_slots', 'Fleet constrained free slots must be an integer >= 0.')
  }
  if (settings.thresholds.fleet_saturated_available_slots !== undefined && (!Number.isInteger(settings.thresholds.fleet_saturated_available_slots) || settings.thresholds.fleet_saturated_available_slots < 0)) {
    push('thresholds', undefined, 'thresholds.fleet_saturated_available_slots', 'Fleet saturated free slots must be an integer >= 0.')
  }
  if (
    settings.thresholds.fleet_constrained_available_slots !== undefined
    && settings.thresholds.fleet_saturated_available_slots !== undefined
    && settings.thresholds.fleet_saturated_available_slots >= settings.thresholds.fleet_constrained_available_slots
  ) {
    // Mirrors the backend write rule: the saturated floor is evaluated first,
    // so an inverted pair makes the constrained tier unreachable.
    push('thresholds', undefined, 'thresholds.fleet_saturated_available_slots', 'Fleet saturated free slots must be less than fleet constrained free slots.')
  }
  if (settings.capacity_planning.headroom_pct < 0 || settings.capacity_planning.headroom_pct >= 100) {
    push('capacity', 'generator', 'capacity_planning.headroom_pct', 'Capacity planning headroom must be between 0 and 100%.')
  }
  if (settings.capacity_planning.generator.cpu_cores <= 0) {
    push('capacity', 'generator', 'capacity_planning.generator.cpu_cores', 'Generator CPU cores must be greater than 0.')
  }
  if (!Number.isInteger(settings.capacity_planning.generator.memory_mb) || settings.capacity_planning.generator.memory_mb < 1) {
    push('capacity', 'generator', 'capacity_planning.generator.memory_mb', 'Generator memory must be an integer >= 1 MB.')
  }
  if (settings.capacity_planning.generator.network_mbps <= 0) {
    push('capacity', 'generator', 'capacity_planning.generator.network_mbps', 'Generator network throughput must be greater than 0 Mbps.')
  }
  if (!Number.isInteger(settings.capacity_planning.generator.max_vusers) || settings.capacity_planning.generator.max_vusers < 1) {
    push('capacity', 'generator', 'capacity_planning.generator.max_vusers', 'Generator max VUsers must be an integer >= 1.')
  }
  if (!Number.isInteger(settings.capacity_planning.availability.configured_available_generators) || settings.capacity_planning.availability.configured_available_generators < 1) {
    push('capacity', 'availability', 'capacity_planning.availability.configured_available_generators', 'Configured available generators must be an integer >= 1.')
  }
  ;(settings.capacity_planning.reservations ?? []).forEach((reservation, index) => {
    if (!reservation.project_id.trim()) {
      push('capacity', 'reservations', `capacity_planning.reservations.${index}.project_id`, 'Each capacity reservation requires a project.')
    }
    if (!Number.isInteger(reservation.reserved_generators) || reservation.reserved_generators < 0) {
      push('capacity', 'reservations', `capacity_planning.reservations.${index}.reserved_generators`, 'Reserved generators must be an integer >= 0.')
    }
    if (reservation.starts_at && reservation.ends_at && new Date(reservation.ends_at) < new Date(reservation.starts_at)) {
      push('capacity', 'reservations', `capacity_planning.reservations.${index}.window`, 'Reservation end must not be before its start.')
    }
  })
  const reservationUsage = reservationUsageSummary(settings)
  if (reservationUsage.overbooked) {
    // Mirrors the backend global-envelope rule so overbooking surfaces before
    // the save round-trips into a 400.
    push('capacity', 'reservations', 'capacity_planning.reservations', `Always-active global reservations (${reservationUsage.reserved}) exceed configured available generators (${reservationUsage.configured}).`)
  }
  if (!Number.isInteger(settings.archive_retention.default_retention_days) || settings.archive_retention.default_retention_days < 1) {
    push('capacity', 'retention', 'archive_retention.default_retention_days', 'Archive retention default days must be an integer >= 1.')
  }
  if (settings.archive_retention.har_retention_days !== undefined &&
      (!Number.isInteger(settings.archive_retention.har_retention_days) || settings.archive_retention.har_retention_days < 1)) {
    push('capacity', 'retention', 'archive_retention.har_retention_days', 'HAR retention days must be an integer >= 1.')
  }
  if (settings.archive_retention.device_evidence_retention_days !== undefined &&
      (!Number.isInteger(settings.archive_retention.device_evidence_retention_days) || (settings.archive_retention.device_evidence_retention_days < 1 && settings.archive_retention.device_evidence_retention_days !== -1))) {
    push('capacity', 'retention', 'archive_retention.device_evidence_retention_days', 'Device evidence retention days must be an integer >= 1, or -1 to keep the files.')
  }
  const blackoutWindowError = validateScheduleWindowPair('Blackout', settings.schedule_defaults.blackout_start_time, settings.schedule_defaults.blackout_end_time)
  if (blackoutWindowError) push('general', 'governance', 'schedule_defaults.blackout', blackoutWindowError)
  const availabilityWindowError = validateScheduleWindowPair('Availability', settings.schedule_defaults.availability_start_time, settings.schedule_defaults.availability_end_time)
  if (availabilityWindowError) push('general', 'governance', 'schedule_defaults.availability', availabilityWindowError)
  if (settings.auth.mode !== 'dev' && settings.auth.mode !== 'disabled' && settings.auth.mode !== 'local' && settings.auth.mode !== 'trusted_headers' && settings.auth.mode !== 'oidc') {
    push('general', 'authentication', 'auth.mode', 'Access control mode must be Dev Bypass, Local Test Login, Trusted Headers, or Native OIDC.')
  }
  if (settings.auth.mode === 'trusted_headers') {
    if (!settings.auth.user_header.trim()) {
      push('general', 'authentication', 'auth.user_header', 'Trusted header auth requires a user header.')
    }
    if (!settings.auth.roles_header.trim() && !settings.auth.project_roles_header.trim()) {
      push('general', 'authentication', 'auth.roles_header', 'Trusted header auth requires a roles header or project roles header.')
    }
    // Mirrors trustedProxyGateConfigured/enforceAuthPosture in pkg/api: without a
    // trust boundary the controller refuses to boot under APEXLOAD_ENV=production,
    // so block the save rather than let the restart brick the platform. The rule
    // is production-only server-side, so an install whose saved posture is already
    // ungated trusted_headers (proof it is not production, see
    // noteServerAuthPosture) keeps saving unrelated settings.
    if (!trustedProxyGateConfigured(settings.auth) && !serverAuthPostureUngatedTrustedHeaders) {
      push('general', 'authentication', 'auth.trusted_proxy_cidrs', 'Trusted header auth requires a trusted proxy CIDR allowlist or a trusted proxy secret environment variable; without one the controller refuses to start in production. Use the source address the controller sees for the gateway — once a gate is set, requests from any other source are rejected.')
    }
    const authURLFields: Array<[string, string | undefined]> = [
      ['Login URL', settings.auth.login_url],
      ['Logout URL', settings.auth.logout_url],
    ]
    authURLFields.forEach(([label, value]) => {
      const error = validateAuthURL(label, value, true)
      if (error) {
        push('general', 'authentication', undefined, error)
      }
    })
  }
  if (settings.auth.mode === 'oidc') {
    if (settings.auth.provider !== 'entra' && !settings.auth.issuer_url?.trim()) {
      push('general', 'authentication', 'auth.issuer_url', 'OIDC auth requires an issuer URL.')
    }
    if (!settings.auth.client_id?.trim()) {
      push('general', 'authentication', 'auth.client_id', 'OIDC auth requires a client ID.')
    }
    if (!settings.auth.client_secret_env_var?.trim()) {
      push('general', 'authentication', 'auth.client_secret_env_var', 'OIDC auth requires a client secret environment variable name.')
    }
    if (!settings.auth.redirect_url?.trim()) {
      push('general', 'authentication', 'auth.redirect_url', 'OIDC auth requires a redirect URL.')
    }
    if (!settings.auth.session_secret_env_var?.trim()) {
      push('general', 'authentication', 'auth.session_secret_env_var', 'OIDC auth requires a session secret environment variable name.')
    }
    if (!settings.auth.scopes || settings.auth.scopes.length === 0) {
      push('general', 'authentication', 'auth.scopes', 'OIDC auth requires at least one scope.')
    }
    if (settings.auth.provider === 'entra') {
      if (!canonicalEntraGUID(settings.auth.entra_tenant_id)) push('general', 'authentication', 'auth.entra_tenant_id', 'Enter the Microsoft Entra tenant GUID.')
      if (!canonicalEntraGUID(settings.auth.client_id)) push('general', 'authentication', 'auth.client_id', 'Enter the Microsoft Entra application client GUID.')
      // Parse each URL on its own so an unparsable value is flagged on its own field.
      const parseURL = (value: string | undefined): URL | null => {
        try {
          return new URL(value || '')
        } catch {
          return null
        }
      }
      const callback = parseURL(settings.auth.redirect_url)
      const logout = parseURL(settings.auth.logout_url)
      if (!callback || callback.protocol !== 'https:' || callback.pathname !== '/api/v1/auth/callback' || callback.search || callback.hash) {
        push('general', 'authentication', 'auth.redirect_url', 'Use the absolute HTTPS controller callback URL.')
      }
      if (!logout) {
        push('general', 'authentication', 'auth.logout_url', 'Register the absolute HTTPS sign-out URL with ?signed_out=1.')
      } else if ((callback && logout.origin !== callback.origin) || logout.pathname !== '/' || logout.search !== '?signed_out=1' || logout.hash) {
        push('general', 'authentication', 'auth.logout_url', 'Use the dashboard HTTPS origin with ?signed_out=1.')
      }
      const lifetime = settings.auth.session_max_age_seconds ?? 28800
      if (!Number.isInteger(lifetime) || lifetime < 1 || lifetime > 43200) {
        push('general', 'authentication', 'auth.session_max_age_seconds', 'Enter a session lifetime between 1 and 43200 seconds.')
      }
      if (settings.auth.graph_enabled && !canonicalEntraGUID(settings.auth.graph_client_id)) {
        push('general', 'authentication', 'auth.graph_client_id', 'Enter the Graph application client GUID.')
      }
      const graphSyncInterval = settings.auth.graph_sync_interval_seconds ?? 1800
      if (!Number.isInteger(graphSyncInterval) || (graphSyncInterval !== 0 && (graphSyncInterval < 300 || graphSyncInterval > 7200))) {
        push('general', 'authentication', 'auth.graph_sync_interval_seconds', 'Graph refresh interval must be 0 to disable or an integer between 300 and 7200 seconds.')
      }
    }
    // Each URL error names its field, so it is shown on (and announced for) that input.
    const oidcURLFields: Array<[string, string, string | undefined, boolean]> = [
      ['Issuer URL', 'auth.issuer_url', settings.auth.issuer_url, false],
      ['Redirect URL', 'auth.redirect_url', settings.auth.redirect_url, false],
      ['Post-Logout Redirect URL', 'auth.logout_url', settings.auth.logout_url, true],
    ]
    oidcURLFields.forEach(([label, field, value, allowAbsolutePath]) => {
      if (settings.auth.provider === 'entra' && field === 'auth.issuer_url') return
      const error = validateAuthURL(label, value, allowAbsolutePath)
      if (error) {
        push('general', 'authentication', field, error)
      }
    })
  }
  if (settings.prometheus.enabled && !settings.prometheus.base_url.trim()) {
    push('integrations', 'prometheus', 'prometheus.base_url', 'Prometheus server URL is required when Prometheus graphs are enabled.')
  }
  if (settings.prometheus.base_url.trim()) {
    try {
      const parsed = new URL(settings.prometheus.base_url)
      if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
        push('integrations', 'prometheus', 'prometheus.base_url', 'Prometheus server URL must use http or https.')
      }
    } catch {
      push('integrations', 'prometheus', 'prometheus.base_url', 'Prometheus server URL must be a valid absolute URL.')
    }
  }
  if (!Number.isInteger(settings.prometheus.timeout_seconds) || settings.prometheus.timeout_seconds < 1 || settings.prometheus.timeout_seconds > 60) {
    push('integrations', 'prometheus', 'prometheus.timeout_seconds', 'Prometheus timeout must be an integer between 1 and 60 seconds.')
  }
  if (settings.grafana?.enabled && (!settings.grafana.base_url.trim() || !settings.grafana.service_account_token_env_var.trim())) {
    push('integrations', 'grafana', 'grafana.base_url', 'Grafana proxy requires a server URL and service-account token environment variable.')
  }
  if (settings.grafana && (!Number.isInteger(settings.grafana.timeout_seconds) || settings.grafana.timeout_seconds < 1 || settings.grafana.timeout_seconds > 60)) {
    push('integrations', 'grafana', 'grafana.timeout_seconds', 'Grafana timeout must be an integer between 1 and 60 seconds.')
  }
  if (settings.opensearch?.timeout_seconds !== undefined && (!Number.isInteger(settings.opensearch.timeout_seconds) || settings.opensearch.timeout_seconds < 1 || settings.opensearch.timeout_seconds > 60)) {
    push('integrations', 'opensearch', 'opensearch.timeout_seconds', 'OpenSearch timeout must be an integer between 1 and 60 seconds.')
  }
  if (settings.powerbi?.enabled) {
    if (!settings.powerbi.tenant_id?.trim() || !settings.powerbi.client_id?.trim() || !settings.powerbi.client_secret_env_var?.trim() || !settings.powerbi.workspace_id?.trim()) {
      push('integrations', 'powerbi', 'powerbi.credentials', 'Power BI publishing requires a tenant ID, client ID, client secret environment variable, and workspace ID.')
    }
    const workspaceId = settings.powerbi.workspace_id?.trim() || ''
    if (workspaceId && !/^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/.test(workspaceId)) {
      push('integrations', 'powerbi', 'powerbi.workspace_id', 'Power BI workspace ID must be a GUID.')
    }
  }
  if (settings.powerbi) {
    const timeout = settings.powerbi.timeout_seconds ?? 30
    if (!Number.isInteger(timeout) || timeout < 1 || timeout > 60) {
      push('integrations', 'powerbi', 'powerbi.timeout_seconds', 'Power BI timeout must be an integer between 1 and 60 seconds.')
    }
  }
  if (settings.confluence) {
    const conf = settings.confluence
    const timeout = conf.timeout_seconds ?? 30
    if (!Number.isInteger(timeout) || timeout < 5 || timeout > 120) {
      push('integrations', 'confluence', 'confluence.timeout_seconds', 'Confluence timeout must be an integer between 5 and 120 seconds.')
    }
    const maxMB = conf.max_attachment_mb ?? 15
    if (!Number.isInteger(maxMB) || maxMB < 1 || maxMB > 50) {
      push('integrations', 'confluence', 'confluence.max_attachment_mb', 'Confluence max attachment size must be an integer between 1 and 50 MB.')
    }
    const publicBase = conf.public_base_url?.trim() || ''
    if (publicBase) {
      try {
        const parsed = new URL(publicBase)
        if ((parsed.protocol !== 'http:' && parsed.protocol !== 'https:') || parsed.username || parsed.password || parsed.search || parsed.hash) {
          push('integrations', 'confluence', 'confluence.public_base_url', 'Confluence public base URL must use http or https without credentials, query strings, or fragments.')
        }
      } catch {
        push('integrations', 'confluence', 'confluence.public_base_url', 'Confluence public base URL must be a valid http or https URL.')
      }
    }
    const nonEmptyHosts = (conf.allowed_hosts || []).filter(entry => entry.trim() !== '')
    if (nonEmptyHosts.length > 64) {
      push('integrations', 'confluence', 'confluence.allowed_hosts', 'Allowed hosts cannot exceed 64 entries.')
    }
    const invalidHost = nonEmptyHosts.find(entry => {
      const raw = entry.trim().toLowerCase()
      if (!raw) return false
      if (raw.includes('[') || raw.includes(']')) {
        return true
      }
      let host = raw
      const portMatch = /^([^:]+):(\d+)$/.exec(raw)
      if (portMatch) {
        const port = Number(portMatch[2])
        if (!Number.isInteger(port) || port < 1 || port > 65535 || portMatch[2].startsWith('0')) {
          return true
        }
        host = portMatch[1]
      }
      if (/[*/:@\s\\?[\]]/.test(host) || host.startsWith('.') || host.endsWith('.') || /^\d{1,3}(\.\d{1,3}){3}$/.test(host)) {
        return true
      }
      return false
    })
    if (invalidHost) {
      push('integrations', 'confluence', 'confluence.allowed_hosts', `Allowed host "${invalidHost}" must be a plain hostname (or host:port) without scheme, wildcard, or IP literal.`)
    }
    const parseIPv4 = (rawAddr: string): number | null => {
      const m = /^(0|[1-9]\d{0,2})\.(0|[1-9]\d{0,2})\.(0|[1-9]\d{0,2})\.(0|[1-9]\d{0,2})$/.exec(rawAddr)
      if (!m) return null
      const octets = [Number(m[1]), Number(m[2]), Number(m[3]), Number(m[4])]
      if (octets.some(o => o > 255)) return null
      return (((octets[0] << 24) | (octets[1] << 16) | (octets[2] << 8) | octets[3]) >>> 0)
    }
    const isAllowedIPv4 = (ip: number, bits: number): boolean => {
      if (bits < 8 || bits > 32) return false
      const mask = bits === 0 ? 0 : (~0 << (32 - bits)) >>> 0
      const net = (ip & mask) >>> 0
      const inRange = (base: number, minBits: number) => {
        const superMask = (~0 << (32 - minBits)) >>> 0
        return bits >= minBits && (net & superMask) >>> 0 === base >>> 0
      }
      return (
        inRange((10 << 24) >>> 0, 8) ||
        inRange(((172 << 24) | (16 << 16)) >>> 0, 12) ||
        inRange(((192 << 24) | (168 << 16)) >>> 0, 16) ||
        inRange(((100 << 24) | (64 << 16)) >>> 0, 10)
      )
    }
    const parseIPv6Hextets = (rawAddr: string): number[] | null => {
      if (!rawAddr || rawAddr.includes('%')) return null
      if ((rawAddr.startsWith(':') && !rawAddr.startsWith('::')) || (rawAddr.endsWith(':') && !rawAddr.endsWith('::'))) {
        return null
      }
      const doubleParts = rawAddr.split('::')
      if (doubleParts.length > 2) return null
      const parseSide = (side: string, allowIPv4Tail: boolean): number[] | null => {
        if (!side) return []
        const parts = side.split(':')
        const out: number[] = []
        for (let i = 0; i < parts.length; i++) {
          const part = parts[i]
          if (part.includes('.')) {
            if (!allowIPv4Tail || i !== parts.length - 1) return null
            const v4 = parseIPv4(part)
            if (v4 === null) return null
            out.push((v4 >>> 16) & 0xffff, v4 & 0xffff)
          } else {
            if (!/^[0-9a-fA-F]{1,4}$/.test(part)) return null
            out.push(Number.parseInt(part, 16))
          }
        }
        return out
      }
      if (doubleParts.length === 1) {
        const groups = parseSide(doubleParts[0], true)
        return groups && groups.length === 8 ? groups : null
      }
      const left = parseSide(doubleParts[0], false)
      const right = parseSide(doubleParts[1], true)
      if (!left || !right) return null
      const zerosNeeded = 8 - left.length - right.length
      if (zerosNeeded < 1) return null
      return [...left, ...new Array<number>(zerosNeeded).fill(0), ...right]
    }
    const maskHextets = (hextets: number[], bits: number): number[] => {
      const masked = [...hextets]
      for (let i = 0; i < 8; i++) {
        const keep = Math.max(0, Math.min(16, bits - i * 16))
        const mask = keep === 0 ? 0 : (0xffff << (16 - keep)) & 0xffff
        masked[i] = masked[i] & mask
      }
      return masked
    }
    const isPrivateOrCGNATCIDR = (raw: string): boolean => {
      const parts = raw.split('/')
      if (parts.length !== 2) return false
      const [addrStr, bitsStr] = parts
      if (!/^(?:0|[1-9]\d{0,2})$/.test(bitsStr)) return false
      const bits = Number(bitsStr)
      const v4 = parseIPv4(addrStr)
      if (v4 !== null) {
        return isAllowedIPv4(v4, bits)
      }
      const h = parseIPv6Hextets(addrStr)
      if (!h || bits < 1 || bits > 128) return false
      if (h[0] === 0 && h[1] === 0 && h[2] === 0 && h[3] === 0 && h[4] === 0 && h[5] === 0xffff) {
        if (bits < 96) return false
        return isAllowedIPv4(((h[6] << 16) | h[7]) >>> 0, bits - 96)
      }
      const masked = maskHextets(h, bits)
      if (bits < 7 || (masked[0] & 0xfe00) !== 0xfc00) {
        return false
      }
      const imdsMasked = maskHextets([0xfd00, 0x0ec2, 0, 0, 0, 0, 0, 0x0254], bits)
      return !masked.every((val, idx) => val === imdsMasked[idx])
    }
    const nonEmptyCIDRs = (conf.approved_private_cidrs || []).filter(entry => entry.trim() !== '')
    if (nonEmptyCIDRs.length > 32) {
      push('integrations', 'confluence', 'confluence.approved_private_cidrs', 'Approved private CIDRs cannot exceed 32 entries.')
    }
    const invalidCIDR = nonEmptyCIDRs.find(entry => !isPrivateOrCGNATCIDR(entry.trim()))
    if (invalidCIDR) {
      push('integrations', 'confluence', 'confluence.approved_private_cidrs', `Approved CIDR "${invalidCIDR}" must be a private RFC 1918, RFC 6598 (100.64.0.0/10), or RFC 4193 CIDR prefix.`)
    }
    const caFile = conf.ca_cert_file?.trim() || ''
    if (caFile && (caFile.length > 1024 || /[\r\n\0]/.test(caFile) || caFile.split(/[\\/]+/).includes('..'))) {
      push('integrations', 'confluence', 'confluence.ca_cert_file', 'Confluence CA certificate file path is invalid or contains parent directory references.')
    }
  }
  if (settings.ai_agent) {
    const ai = settings.ai_agent
    const provider = normalizeAIAgentProviderId(ai.provider)
    if (provider !== 'openai_compatible' && provider !== 'anthropic' && provider !== 'gemini') {
      push('integrations', 'ai-agent', 'ai_agent.provider', 'AI agent provider must be openai_compatible, anthropic, or gemini.')
    }
    const baseUrl = ai.base_url?.trim() || ''
    if (!baseUrl) {
      push('integrations', 'ai-agent', 'ai_agent.base_url', 'AI agent base URL is required.')
    } else {
      try {
        const parsed = new URL(baseUrl)
        if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
          push('integrations', 'ai-agent', 'ai_agent.base_url', 'AI agent base URL must use http or https.')
        } else if (parsed.username || parsed.password) {
          push('integrations', 'ai-agent', 'ai_agent.base_url', 'AI agent base URL must not contain embedded credentials.')
        } else if (parsed.search || parsed.hash) {
          push('integrations', 'ai-agent', 'ai_agent.base_url', 'AI agent base URL must not include a query string or fragment.')
        }
      } catch {
        push('integrations', 'ai-agent', 'ai_agent.base_url', 'AI agent base URL must be a valid http or https URL.')
      }
    }
    const timeout = ai.timeout_seconds ?? 30
    if (!Number.isInteger(timeout) || timeout < 1 || timeout > 120) {
      push('integrations', 'ai-agent', 'ai_agent.timeout_seconds', 'AI agent timeout must be an integer between 1 and 120 seconds.')
    }
    const maxTokens = ai.max_tokens ?? 2048
    if (!Number.isInteger(maxTokens) || maxTokens < 64 || maxTokens > 8192) {
      push('integrations', 'ai-agent', 'ai_agent.max_tokens', 'AI agent max tokens must be an integer between 64 and 8192.')
    }
    const maxTemperature = provider === 'anthropic' ? 1 : 2
    if (ai.temperature !== undefined && (!Number.isFinite(ai.temperature) || ai.temperature < 0 || ai.temperature > maxTemperature)) {
      push('integrations', 'ai-agent', 'ai_agent.temperature', `AI agent temperature must be a number between 0 and ${maxTemperature}.`)
    }
    const envVar = ai.api_key_env_var?.trim() || ''
    if (envVar && !/^APEXLOAD_[A-Za-z0-9_]+$/.test(envVar)) {
      push('integrations', 'ai-agent', 'ai_agent.api_key_env_var', 'Environment variable name must start with APEXLOAD_ and use letters, digits, or underscores.')
    }
    if ((ai.system_prompt?.length || 0) > 4000) {
      push('integrations', 'ai-agent', 'ai_agent.system_prompt', 'Administrator system prompt must not exceed 4000 characters.')
    }
    if (ai.enabled && !ai.model?.trim()) {
      push('integrations', 'ai-agent', 'ai_agent.model', 'Model name is required when AI agent is enabled.')
    }
  }
  if (settings.admin_support) {
    const sup = settings.admin_support
    const guidPattern = /^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/
    const authMode = (sup.entra_auth_mode || 'client_secret').trim()
    if (authMode !== 'client_secret' && authMode !== 'workload_identity') {
      push('integrations', 'admin-support', 'admin_support.entra_auth_mode', 'Entra authentication mode must be client_secret or workload_identity.')
    }
    const dashUrl = sup.dashboard_base_url?.trim() || ''
    if (sup.enabled && !dashUrl) {
      push('integrations', 'admin-support', 'admin_support.dashboard_base_url', 'Dashboard base URL is required when Admin support channel is enabled.')
    } else if (dashUrl) {
      try {
        const parsed = new URL(dashUrl)
        if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
          push('integrations', 'admin-support', 'admin_support.dashboard_base_url', 'Dashboard base URL must use http or https.')
        } else if (parsed.username || parsed.password) {
          push('integrations', 'admin-support', 'admin_support.dashboard_base_url', 'Dashboard base URL must not contain embedded credentials.')
        } else if (parsed.search || parsed.hash) {
          push('integrations', 'admin-support', 'admin_support.dashboard_base_url', 'Dashboard base URL must not include a query string or fragment.')
        }
      } catch {
        push('integrations', 'admin-support', 'admin_support.dashboard_base_url', 'Dashboard base URL must be a valid absolute URL.')
      }
    }
    const tenantId = sup.tenant_id?.trim() || ''
    if (sup.enabled && !tenantId) {
      push('integrations', 'admin-support', 'admin_support.tenant_id', 'Tenant ID is required when Admin support channel is enabled.')
    } else if (tenantId && !guidPattern.test(tenantId)) {
      push('integrations', 'admin-support', 'admin_support.tenant_id', 'Tenant ID must be a valid GUID.')
    }
    const clientId = sup.client_id?.trim() || ''
    if (sup.enabled && !clientId) {
      push('integrations', 'admin-support', 'admin_support.client_id', 'Client ID is required when Admin support channel is enabled.')
    } else if (clientId && !guidPattern.test(clientId)) {
      push('integrations', 'admin-support', 'admin_support.client_id', 'Client ID must be a valid GUID.')
    }
    const authBaseUrl = (sup.auth_base_url ?? 'https://login.microsoftonline.com').trim()
    if (!authBaseUrl) {
      push('integrations', 'admin-support', 'admin_support.auth_base_url', 'Authority base URL is required.')
    } else {
      try {
        const parsed = new URL(authBaseUrl)
        if ((parsed.protocol !== 'https:' && parsed.protocol !== 'http:') || parsed.username || parsed.password || parsed.search || parsed.hash) {
          push('integrations', 'admin-support', 'admin_support.auth_base_url', 'Authority base URL must be a clean https origin without credentials, query, or fragment.')
        }
      } catch {
        push('integrations', 'admin-support', 'admin_support.auth_base_url', 'Authority base URL must be a valid URL.')
      }
    }
    const scope = (sup.scope ?? 'https://service.flow.microsoft.com/.default').trim()
    if (!scope || !scope.endsWith('/.default')) {
      push('integrations', 'admin-support', 'admin_support.scope', 'OAuth scope must be an audience ending in /.default.')
    }
    if ((sup.channel_label?.length || 0) > 120) {
      push('integrations', 'admin-support', 'admin_support.channel_label', 'Channel label must not exceed 120 characters.')
    }
    if ((sup.guidance?.length || 0) > 500) {
      push('integrations', 'admin-support', 'admin_support.guidance', 'Operator guidance must not exceed 500 characters.')
    }
    const secretEnv = sup.client_secret_env_var?.trim() || ''
    if (secretEnv && !/^APEXLOAD_[A-Za-z0-9_]+$/.test(secretEnv)) {
      push('integrations', 'admin-support', 'admin_support.client_secret_env_var', 'Environment variable name must start with APEXLOAD_ and use letters, digits, or underscores.')
    }
    const webhookEnv = sup.webhook_url_env_var?.trim() || ''
    if (webhookEnv && !/^APEXLOAD_[A-Za-z0-9_]+$/.test(webhookEnv)) {
      push('integrations', 'admin-support', 'admin_support.webhook_url_env_var', 'Environment variable name must start with APEXLOAD_ and use letters, digits, or underscores.')
    }
    const retention = sup.retention_days ?? 30
    if (!Number.isInteger(retention) || retention < 1 || retention > 365) {
      push('integrations', 'admin-support', 'admin_support.retention_days', 'Resolved bundle retention must be an integer between 1 and 365 days.')
    }
  }
  const clientAppAvailability = settings.client_app?.availability || 'disabled'
  if (clientAppAvailability !== 'enabled' && clientAppAvailability !== 'disabled') {
    push('general', 'platform', 'client_app.availability', 'Desktop client availability must be enabled or disabled.')
  }
  settings.notifications.webhooks.forEach((webhook, index) => {
    const label = `Notification webhook ${index + 1}`
    if (!webhook.url_redacted) {
      if (!webhook.url.trim()) {
        push('integrations', 'notifications', `notifications.webhooks.${index}.url`, `${label} requires a destination URL.`)
      } else {
        try {
          const parsed = new URL(webhook.url)
          if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
            push('integrations', 'notifications', `notifications.webhooks.${index}.url`, `${label} URL must use http or https.`)
          } else if (containsRedactedWebhookUrlPlaceholder(webhook.url)) {
            push('integrations', 'notifications', `notifications.webhooks.${index}.url`, `${label} URL contains a redacted placeholder; enter the full webhook URL.`)
          }
        } catch {
          push('integrations', 'notifications', `notifications.webhooks.${index}.url`, `${label} URL must be a valid absolute URL.`)
        }
      }
    }
    if (webhook.format !== 'slack' && webhook.format !== 'teams' && webhook.format !== 'dynatrace' && webhook.format !== 'grafana' && webhook.format !== 'cloudevents') {
      push('integrations', 'notifications', `notifications.webhooks.${index}.format`, `${label} format must be Slack, Microsoft Teams, Dynatrace, Grafana or CloudEvents.`)
    }
    if (webhook.format === 'grafana' && !webhook.api_token?.trim() && !webhook.has_api_token) {
      push('integrations', 'notifications', `notifications.webhooks.${index}.api_token`, `${label} requires a Grafana service account token.`)
    }
    if (webhook.format === 'dynatrace') {
      if (!webhook.api_token?.trim() && !webhook.has_api_token) {
        push('integrations', 'notifications', `notifications.webhooks.${index}.api_token`, `${label} requires a Dynatrace API token.`)
      }
      if (webhook.timeout_minutes !== undefined && (!Number.isFinite(webhook.timeout_minutes) || webhook.timeout_minutes < 0 || webhook.timeout_minutes > 360)) {
        push('integrations', 'notifications', `notifications.webhooks.${index}.timeout_minutes`, `${label} Dynatrace timeout must be between 0 and 360 minutes.`)
      }
    }
  })
  return issues
}

export function normalizeDashboardSystemSettings(settings: DashboardSystemSettings): DashboardSystemSettings {
  // Only server payloads (initial load and save responses) reach this function,
  // so it is the one place that sees the persisted auth posture.
  noteServerAuthPosture(settings.auth)
  return {
    revision: typeof settings.revision === 'string' ? settings.revision : '',
    general: {
      ...DEFAULT_SETTINGS.general,
      ...settings.general,
    },
    thresholds: {
      ...DEFAULT_SETTINGS.thresholds,
      ...settings.thresholds,
    },
    capacity_planning: {
      ...DEFAULT_SETTINGS.capacity_planning,
      ...settings.capacity_planning,
      generator: {
        ...DEFAULT_SETTINGS.capacity_planning.generator,
        ...settings.capacity_planning.generator,
      },
      availability: {
        ...DEFAULT_SETTINGS.capacity_planning.availability,
        ...settings.capacity_planning.availability,
      },
      reservations: settings.capacity_planning.reservations ? [...settings.capacity_planning.reservations] : [],
    },
    archive_retention: {
      ...DEFAULT_SETTINGS.archive_retention,
      ...settings.archive_retention,
      policies: settings.archive_retention?.policies ? [...settings.archive_retention.policies] : [],
    },
    schedule_defaults: {
      ...DEFAULT_SETTINGS.schedule_defaults,
      ...settings.schedule_defaults,
    },
    notifications: {
      webhooks: (settings.notifications?.webhooks || []).map(webhook => {
        const normalized: DashboardSystemSettings['notifications']['webhooks'][number] = {
          ...webhook,
          api_token: webhook.api_token || '',
          events: webhook.events ? [...webhook.events] : [],
          has_api_token: Boolean(webhook.has_api_token),
        }
        if (webhook.url_redacted) {
          normalized.url_redacted = true
        } else {
          delete normalized.url_redacted
        }
        return normalized
      }),
    },
    auth: {
      ...DEFAULT_SETTINGS.auth,
      ...settings.auth,
	      scopes: settings.auth?.scopes ? [...settings.auth.scopes] : [...(DEFAULT_SETTINGS.auth.scopes || [])],
	      trusted_proxy_cidrs: settings.auth?.trusted_proxy_cidrs ? [...settings.auth.trusted_proxy_cidrs] : [],
      mode: normalizeDashboardAuthMode(settings.auth?.mode),
    },
    github: {
      ...DEFAULT_SETTINGS.github,
      ...settings.github,
      scopes: settings.github?.scopes ? [...settings.github.scopes] : [...DEFAULT_SETTINGS.github.scopes],
      app_id: Number(settings.github?.app_id || 0),
      checks_enabled: Boolean(settings.github?.checks_enabled),
    },
    prometheus: {
      ...DEFAULT_SETTINGS.prometheus,
      ...settings.prometheus,
      enabled: Boolean(settings.prometheus?.enabled),
      base_url: settings.prometheus?.base_url || '',
      timeout_seconds: Number(settings.prometheus?.timeout_seconds || DEFAULT_SETTINGS.prometheus.timeout_seconds),
      bearer_token_env_var: settings.prometheus?.bearer_token_env_var || '',
      allow_label_values: Boolean(settings.prometheus?.allow_label_values),
    },
    grafana: {
      ...DEFAULT_SETTINGS.grafana!,
      ...settings.grafana,
      enabled: Boolean(settings.grafana?.enabled),
      base_url: settings.grafana?.base_url || '',
      service_account_token_env_var: settings.grafana?.service_account_token_env_var || '',
      timeout_seconds: Number(settings.grafana?.timeout_seconds || DEFAULT_SETTINGS.grafana!.timeout_seconds),
    },
    // Dropping this key would silently wipe the stored Power BI configuration
    // on the next settings save (the backend zero value validates clean).
    powerbi: {
      ...DEFAULT_SETTINGS.powerbi!,
      ...settings.powerbi,
      enabled: Boolean(settings.powerbi?.enabled),
      timeout_seconds: Number(settings.powerbi?.timeout_seconds || DEFAULT_SETTINGS.powerbi!.timeout_seconds),
    },
    confluence: {
      ...DEFAULT_SETTINGS.confluence!,
      ...settings.confluence,
      enabled: settings.confluence?.enabled ?? true,
      allow_data_center: settings.confluence?.allow_data_center ?? true,
      allow_cloud: settings.confluence?.allow_cloud ?? true,
      allow_html_attachments: settings.confluence?.allow_html_attachments ?? true,
      allowed_hosts: settings.confluence?.allowed_hosts ? [...settings.confluence.allowed_hosts] : [],
      approved_private_cidrs: settings.confluence?.approved_private_cidrs ? [...settings.confluence.approved_private_cidrs] : [],
      timeout_seconds: Number(settings.confluence?.timeout_seconds ?? DEFAULT_SETTINGS.confluence!.timeout_seconds),
      max_attachment_mb: Number(settings.confluence?.max_attachment_mb ?? DEFAULT_SETTINGS.confluence!.max_attachment_mb),
    },
    ai_agent: {
      ...DEFAULT_SETTINGS.ai_agent!,
      ...settings.ai_agent,
      enabled: Boolean(settings.ai_agent?.enabled),
      provider: normalizeAIAgentProviderId(settings.ai_agent?.provider || DEFAULT_SETTINGS.ai_agent!.provider),
      base_url: settings.ai_agent?.base_url?.trim() || defaultAIAgentBaseUrlForProvider(settings.ai_agent?.provider || DEFAULT_SETTINGS.ai_agent!.provider),
      timeout_seconds: Number(settings.ai_agent?.timeout_seconds || DEFAULT_SETTINGS.ai_agent!.timeout_seconds),
      max_tokens: Number(settings.ai_agent?.max_tokens || DEFAULT_SETTINGS.ai_agent!.max_tokens),
    },
    admin_support: {
      ...DEFAULT_SETTINGS.admin_support!,
      ...settings.admin_support,
      enabled: Boolean(settings.admin_support?.enabled),
      allow_agent_requests: Boolean(settings.admin_support?.allow_agent_requests),
      entra_auth_mode: settings.admin_support?.entra_auth_mode === 'workload_identity' ? 'workload_identity' : 'client_secret',
      auth_base_url: settings.admin_support?.auth_base_url?.trim() || DEFAULT_SETTINGS.admin_support!.auth_base_url,
      scope: settings.admin_support?.scope?.trim() || DEFAULT_SETTINGS.admin_support!.scope,
      retention_days: Number(settings.admin_support?.retention_days || DEFAULT_SETTINGS.admin_support!.retention_days),
    },
    client_app: {
      ...DEFAULT_SETTINGS.client_app,
      ...settings.client_app,
      availability: settings.client_app?.availability === 'enabled' ? 'enabled' : 'disabled',
    },
    client_downloads: {
      ...DEFAULT_SETTINGS.client_downloads,
      ...settings.client_downloads,
      // Default to enabled; only an explicit false disables (matches the
      // server-side default and migration behaviour).
      enabled: settings.client_downloads?.enabled !== false,
    },
    script_imports: {
      ...DEFAULT_SETTINGS.script_imports,
      ...settings.script_imports,
      allow_source_secret_migration: settings.script_imports?.allow_source_secret_migration === true,
      allow_retained_credential_transport_edits: settings.script_imports?.allow_retained_credential_transport_edits === true,
    },
    // This function rebuilds the object key by key: without this entry the
    // section would be dropped on load and wiped by the next save.
    metric_slas: {
      defaults: Array.isArray(settings.metric_slas?.defaults)
        ? settings.metric_slas.defaults.map(sla => ({ ...sla, dimensions: sla.dimensions ? { ...sla.dimensions } : undefined }))
        : [],
    },
  }
}

export function deriveLiveGeneratorPreset(inventory: SystemInventoryResponse) {
  if (inventory.execution_mode !== 'distributed') {
    throw new Error('Live generator capacity is only available when the controller is running in distributed mode.')
  }

  const connectedGenerators = inventory.generators.filter(generator => generator.status === 'connected')
  if (connectedGenerators.length === 0) {
    throw new Error('No connected load generator pods are reporting live capacity right now.')
  }

  const totalCapacities = connectedGenerators
    .map(generator => generator.max_vusers || (generator.available_capacity + generator.active_vusers))
    .filter(capacity => capacity > 0)
  const cpuLimits = connectedGenerators
    .map(generator => generator.cpu_limit_cores)
    .filter(limit => limit > 0)
  const memoryLimits = connectedGenerators
    .map(generator => generator.memory_limit_bytes)
    .filter(limit => limit > 0)

  if (totalCapacities.length === 0) {
    throw new Error('Connected generator pods did not report a usable VUser capacity snapshot.')
  }

  return {
    configuredAvailableGenerators: connectedGenerators.length,
    maxVUsers: Math.max(1, Math.floor(Math.min(...totalCapacities))),
    cpuCores: cpuLimits.length > 0 ? Math.min(...cpuLimits) : undefined,
    memoryMB: memoryLimits.length > 0 ? Math.max(1, Math.floor(Math.min(...memoryLimits) / (1024 * 1024))) : undefined,
    generatorCount: connectedGenerators.length,
  }
}

export function usesDefaultGeneratorCapacity(settings: DashboardSystemSettings) {
  const generator = settings.capacity_planning.generator
  const availability = settings.capacity_planning.availability
  return (
    generator.cpu_cores === DEFAULT_SETTINGS.capacity_planning.generator.cpu_cores &&
    generator.memory_mb === DEFAULT_SETTINGS.capacity_planning.generator.memory_mb &&
    generator.network_mbps === DEFAULT_SETTINGS.capacity_planning.generator.network_mbps &&
    generator.max_vusers === DEFAULT_SETTINGS.capacity_planning.generator.max_vusers &&
    availability.configured_available_generators === DEFAULT_SETTINGS.capacity_planning.availability.configured_available_generators
  )
}

export function applyLiveGeneratorPresetToSettings(settings: DashboardSystemSettings, preset: ReturnType<typeof deriveLiveGeneratorPreset>): DashboardSystemSettings {
  return {
    ...settings,
    capacity_planning: {
      ...settings.capacity_planning,
      generator: {
        ...settings.capacity_planning.generator,
        cpu_cores: preset.cpuCores ?? settings.capacity_planning.generator.cpu_cores,
        memory_mb: preset.memoryMB ?? settings.capacity_planning.generator.memory_mb,
        max_vusers: preset.maxVUsers,
      },
      availability: {
        ...settings.capacity_planning.availability,
        configured_available_generators: preset.configuredAvailableGenerators,
      },
    },
  }
}
