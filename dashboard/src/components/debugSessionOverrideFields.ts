import { CANONICAL_RUNTIME_GROUPS, getCanonicalGroupForPath, getCanonicalRuntimeGroup, type CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'
import {
  LOG_LEVEL_OPTIONS,
  LOG_MAX_RESPONSE_BYTES,
  MAX_ERROR_RETRIES,
  MAX_HTTP_CONNS_PER_HOST,
  MAX_HTTP_REDIRECTS,
  MAX_HTTP_TIMEOUT_MS,
  MAX_PROTOCOL_TIMEOUT_MS,
  MAX_THINK_TIME_PERCENT,
  RETRY_BACKOFF_OPTIONS,
  SOAP_PASSWORD_TYPE_OPTIONS,
  SOAP_VERSION_OPTIONS,
  THINK_TIME_TYPE_OPTIONS,
  TLS_VERSION_OPTIONS,
  type OverrideOption,
} from './runtime-settings/scenarioOverrideOptions'
import { HTTP_VERSION_OPTIONS } from './httpVersionModel'
import { effectiveRuntimeValue, overrideFieldValue } from './runtimeSettingsModel'
import { isSessionOverridden, promoteSessionOverrides, scriptDefaultHeaderValue, sessionOverridePaths, type DebugSessionOverrideDraft } from './debugSessionOverrides'
import type { ScriptConfig } from '../types/scripts'
import { isDebugHttpLikeProtocol } from './debuggerExperience'
import { effectiveRuntimeFieldLabel } from './runtime-settings/effectiveRuntimeSummaryModel'
import { formatOverrideEntryValue } from './runtime-settings/scenarioOverrideValues'
import { MAX_THINK_TIME_MULTIPLIER, thinkTimeUsesStdDeviation } from './thinkTimeConfig'

// The fields the debugger's session runtime overrides editor offers, by
// canonical group. Kept apart from debugSessionOverrides.ts so this table and
// its option lists load with the lazy editor, not with the ScriptEditor chunk.

export type DebugOverrideFieldKind = 'text' | 'url' | 'number' | 'select' | 'tri' | 'secret' | 'username'

export interface DebugOverrideFieldSpec {
  path: string
  label: string
  kind: DebugOverrideFieldKind
  group: CanonicalRuntimeGroupId
  /**
   * 'http' = HTTP-like protocols only; 'soap' = SOAP only; 'target' = every
   * protocol whose executor reads config.base_url; unset = every protocol.
   */
  scope?: 'http' | 'soap' | 'target'
  /**
   * Shown only while the effective think-time type uses it (std dev for
   * gaussian, percentages for random_percentage), or while the session sets it.
   */
  thinkTimeMode?: 'std' | 'percent'
  /**
   * A WS-Security UsernameToken leaf that only makes sense on a token: with no
   * username in the script or the session, an override would allocate a token
   * that validation then refuses (username and password are required).
   */
  requiresUsernameToken?: boolean
  options?: readonly OverrideOption[]
  min?: number
  max?: number
  /** Accepts decimals (think-time multiplier). */
  decimal?: boolean
  /**
   * A select choice that overrides the path with the empty value, apart from
   * Inherit: the script's pinned HTTP version or auth scheme turned off for the
   * session (auto-negotiate, no authentication).
   */
  explicitEmptyLabel?: string
}

const PROXY_MODE_OPTIONS: readonly OverrideOption[] = [
  { value: 'none', label: 'None' },
  { value: 'system', label: 'System' },
  { value: 'pac', label: 'PAC script' },
  { value: 'custom', label: 'Custom' },
]

const AUTH_TYPE_OPTIONS: readonly OverrideOption[] = [
  { value: 'basic', label: 'Basic' },
  { value: 'bearer', label: 'Bearer' },
  { value: 'ntlm', label: 'NTLM' },
  { value: 'negotiate', label: 'Negotiate (NTLM)' },
  { value: 'negotiate_any', label: 'Any challenge (Basic, Digest, NTLM, Negotiate)' },
  { value: 'digest', label: 'Digest' },
]

const HTTP_VERSION_OVERRIDE_OPTIONS: readonly OverrideOption[] = HTTP_VERSION_OPTIONS
  .filter(option => option.value !== '')
  .map(option => ({ value: option.value, label: option.label }))

// Timeouts and max connections per host are omitempty ints where 0 means the
// engine default (dsl.HTTPConfig), so an override starts at 1. Every upper
// bound is the one script validation enforces at run start
// (scenarioOverrideOptions.parity.test.ts ties the constants to the Go limits).
const AUTHORED_DEBUG_OVERRIDE_FIELDS: readonly Omit<DebugOverrideFieldSpec, 'label'>[] = [
  { path: 'base_url', kind: 'url', group: 'target_identity', scope: 'target' },
  { path: 'http.user_agent', kind: 'text', group: 'target_identity', scope: 'http' },
  { path: 'think_time.type', kind: 'select', group: 'think_time', options: THINK_TIME_TYPE_OPTIONS },
  { path: 'think_time.mean_ms', kind: 'number', group: 'think_time', min: 0, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'think_time.std_ms', kind: 'number', group: 'think_time', min: 0, max: MAX_PROTOCOL_TIMEOUT_MS, thinkTimeMode: 'std' },
  { path: 'think_time.min_percent', kind: 'number', group: 'think_time', min: 0, max: MAX_THINK_TIME_PERCENT, decimal: true, thinkTimeMode: 'percent' },
  { path: 'think_time.max_percent', kind: 'number', group: 'think_time', min: 0, max: MAX_THINK_TIME_PERCENT, decimal: true, thinkTimeMode: 'percent' },
  { path: 'think_time.min_ms', kind: 'number', group: 'think_time', min: 0, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'think_time.max_ms', kind: 'number', group: 'think_time', min: 0, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'think_time.multiplier', kind: 'number', group: 'think_time', min: 0, max: MAX_THINK_TIME_MULTIPLIER, decimal: true },
  { path: 'think_time.limit_ms', kind: 'number', group: 'think_time', min: 0, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'http.version', kind: 'select', group: 'transport_connections', scope: 'http', options: HTTP_VERSION_OVERRIDE_OPTIONS, explicitEmptyLabel: HTTP_VERSION_OPTIONS[0].label },
  { path: 'http.request_timeout_ms', kind: 'number', group: 'transport_connections', scope: 'http', min: 1, max: MAX_HTTP_TIMEOUT_MS },
  { path: 'http.connect_timeout_ms', kind: 'number', group: 'transport_connections', scope: 'http', min: 1, max: MAX_HTTP_TIMEOUT_MS },
  { path: 'http.tls_timeout_ms', kind: 'number', group: 'transport_connections', scope: 'http', min: 1, max: MAX_HTTP_TIMEOUT_MS },
  { path: 'http.idle_timeout_ms', kind: 'number', group: 'transport_connections', scope: 'http', min: 1, max: MAX_HTTP_TIMEOUT_MS },
  { path: 'http.max_conns_per_host', kind: 'number', group: 'transport_connections', scope: 'http', min: 1, max: MAX_HTTP_CONNS_PER_HOST },
  { path: 'http.keep_alive', kind: 'tri', group: 'transport_connections', scope: 'http' },
  { path: 'http.tls.min_version', kind: 'select', group: 'security_proxy_auth', scope: 'http', options: TLS_VERSION_OPTIONS },
  { path: 'http.tls.max_version', kind: 'select', group: 'security_proxy_auth', scope: 'http', options: TLS_VERSION_OPTIONS },
  { path: 'http.tls.insecure_skip_verify', kind: 'tri', group: 'security_proxy_auth', scope: 'http' },
  { path: 'http.proxy_mode', kind: 'select', group: 'security_proxy_auth', scope: 'http', options: PROXY_MODE_OPTIONS },
  { path: 'http.proxy.url', kind: 'text', group: 'security_proxy_auth', scope: 'http' },
  // Proxy mode offers PAC script, which validation refuses without a PAC URL.
  { path: 'http.proxy.pac_url', kind: 'url', group: 'security_proxy_auth', scope: 'http' },
  { path: 'http.proxy.username', kind: 'username', group: 'security_proxy_auth', scope: 'http' },
  { path: 'http.proxy.password', kind: 'secret', group: 'security_proxy_auth', scope: 'http' },
  { path: 'http.auth.type', kind: 'select', group: 'security_proxy_auth', scope: 'http', options: AUTH_TYPE_OPTIONS, explicitEmptyLabel: 'None' },
  { path: 'http.auth.username', kind: 'username', group: 'security_proxy_auth', scope: 'http' },
  { path: 'http.auth.password', kind: 'secret', group: 'security_proxy_auth', scope: 'http' },
  { path: 'http.auth.token', kind: 'secret', group: 'security_proxy_auth', scope: 'http' },
  { path: 'http.auth.domain', kind: 'text', group: 'security_proxy_auth', scope: 'http' },
  { path: 'soap.ws_security.username_token.username', kind: 'username', group: 'security_proxy_auth', scope: 'soap' },
  { path: 'soap.ws_security.username_token.password', kind: 'secret', group: 'security_proxy_auth', scope: 'soap' },
  { path: 'soap.ws_security.username_token.password_type', kind: 'select', group: 'security_proxy_auth', scope: 'soap', options: SOAP_PASSWORD_TYPE_OPTIONS, requiresUsernameToken: true },
  { path: 'soap.ws_security.username_token.nonce', kind: 'tri', group: 'security_proxy_auth', scope: 'soap', requiresUsernameToken: true },
  { path: 'soap.ws_security.username_token.created', kind: 'tri', group: 'security_proxy_auth', scope: 'soap', requiresUsernameToken: true },
  // Validation sets no upper bound on the timestamp lifetime.
  { path: 'soap.ws_security.timestamp.ttl_seconds', kind: 'number', group: 'security_proxy_auth', scope: 'soap', min: 0 },
  { path: 'http.max_redirects', kind: 'number', group: 'protocol_behavior_session', scope: 'http', min: 0, max: MAX_HTTP_REDIRECTS },
  { path: 'http.cookies_enabled', kind: 'tri', group: 'protocol_behavior_session', scope: 'http' },
  { path: 'soap.version', kind: 'select', group: 'protocol_behavior_session', scope: 'soap', options: SOAP_VERSION_OPTIONS },
  { path: 'soap.fault_handling.fail_on_fault', kind: 'tri', group: 'protocol_behavior_session', scope: 'soap' },
  { path: 'error_handling.max_retries', kind: 'number', group: 'errors_logging_diagnostics', min: 0, max: MAX_ERROR_RETRIES },
  { path: 'error_handling.retry_delay_ms', kind: 'number', group: 'errors_logging_diagnostics', min: 1, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'error_handling.retry_backoff', kind: 'select', group: 'errors_logging_diagnostics', options: RETRY_BACKOFF_OPTIONS },
  { path: 'error_handling.snapshot_on_error', kind: 'tri', group: 'errors_logging_diagnostics' },
  // The script's VUser log level (disabled/standard/extended), apart from the
  // debugger's own Log level option, which filters only the debugger log.
  { path: 'log.level', kind: 'select', group: 'errors_logging_diagnostics', options: LOG_LEVEL_OPTIONS },
  { path: 'log.on_error_only', kind: 'tri', group: 'errors_logging_diagnostics' },
  { path: 'log.max_response_bytes', kind: 'number', group: 'errors_logging_diagnostics', min: 0, max: LOG_MAX_RESPONSE_BYTES },
]

// Each field takes the shared read-only view's name (effectiveRuntimeFieldLabel), unit
// included, so the debugger, the group editor and the run report call one field the same thing.
export const DEBUG_OVERRIDE_FIELDS: readonly DebugOverrideFieldSpec[] = AUTHORED_DEBUG_OVERRIDE_FIELDS.map(spec => ({ ...spec, label: effectiveRuntimeFieldLabel(spec.path) }))

/** The header map whose keys the editor overrides one at a time (http.default_headers.NAME). */
export const DEBUG_HEADER_MAP_PATH = 'http.default_headers'

/** The heading of the per-header editor the panel renders for HTTP-like protocols. */
export const DEBUG_HEADER_EDITOR_LABEL = 'Default headers'

export { isDebugHttpLikeProtocol }

/**
 * Protocols whose executors never read config.base_url (pkg/dsl
 * protocolAllowsEmptyBaseURL less browser, which resolves relative navigation
 * against it): they connect through their own broker, DSN or device settings.
 */
const PROTOCOLS_WITHOUT_BASE_URL = new Set(['database', 'jms', 'kafka', 'eventhubs', 'network', 'java_vuser', 'appium', 'sap_gui'])

/** Whether a field's protocol scope admits `protocol`. */
function fieldAppliesToProtocol(field: DebugOverrideFieldSpec, protocol?: string): boolean {
  if (field.scope === undefined) return true
  if (field.scope === 'http') return isDebugHttpLikeProtocol(protocol)
  if (field.scope === 'target') return !PROTOCOLS_WITHOUT_BASE_URL.has((protocol || 'http').trim().toLowerCase())
  return (protocol || '').trim().toLowerCase() === 'soap'
}

/** Whether the effective think-time type uses a mode-specific field. */
export function thinkTimeModeUsesField(spec: DebugOverrideFieldSpec, thinkTimeType: unknown): boolean {
  if (spec.thinkTimeMode === undefined) return true
  const type = typeof thinkTimeType === 'string' ? thinkTimeType.trim().toLowerCase() : ''
  return spec.thinkTimeMode === 'std' ? thinkTimeUsesStdDeviation(type) : type === 'random_percentage'
}

/** Session overrides cover these settings only; the rest come from the script's runtime settings. */
export const DEBUG_SESSION_OVERRIDE_SCOPE = 'Session overrides cover the base URL, HTTP, SOAP, think time, error handling and logging settings.'

/**
 * What the panel renders as rail search references, so debug search hits exactly what it shows:
 * the offered fields (a mode-specific think-time field only while the effective type uses it or
 * the session sets it, as the panel filters them), and for HTTP-like protocols the Default
 * headers editor with each session header row.
 */
export function debugOverrideSearchFields(
  protocol?: string,
  shown: { thinkTimeType?: unknown; overrides?: DebugSessionOverrideDraft } = {},
): Array<{ path: string; group: CanonicalRuntimeGroupId; label: string }> {
  const fields = DEBUG_OVERRIDE_FIELDS
    .filter(field => fieldAppliesToProtocol(field, protocol))
    .filter(field => thinkTimeModeUsesField(field, shown.thinkTimeType) || isSessionOverridden(shown.overrides, field.path))
    .map(field => ({ path: field.path, group: field.group, label: field.label }))
  if (!isDebugHttpLikeProtocol(protocol)) return fields
  const headerGroup: CanonicalRuntimeGroupId = 'protocol_behavior_session'
  return [
    ...fields,
    { path: DEBUG_HEADER_MAP_PATH, group: headerGroup, label: DEBUG_HEADER_EDITOR_LABEL },
    ...sessionHeaderOverrides(shown.overrides).map(row => ({ path: row.path, group: headerGroup, label: `Header ${row.name}` })),
  ]
}

/** The fields a group offers for a protocol. */
export function debugOverrideFieldsFor(group: CanonicalRuntimeGroupId, protocol?: string): DebugOverrideFieldSpec[] {
  return DEBUG_OVERRIDE_FIELDS.filter(field => field.group === group && fieldAppliesToProtocol(field, protocol))
}

/** The session's per-header overrides (name → value; undefined = explicit removal). */
export function sessionHeaderOverrides(draft?: DebugSessionOverrideDraft): Array<{ name: string; path: string; value: unknown }> {
  const prefix = `${DEBUG_HEADER_MAP_PATH}.`
  return sessionOverridePaths(draft)
    .filter(path => path.startsWith(prefix))
    .map(path => ({ name: path.slice(prefix.length), path, value: overrideFieldValue(draft, path) }))
}

/** Every overridden path no field control renders (so each still has a reset). */
export function unrenderedSessionOverrides(draft: DebugSessionOverrideDraft | undefined, protocol?: string): string[] {
  const httpLike = isDebugHttpLikeProtocol(protocol)
  const rendered = new Set(DEBUG_OVERRIDE_FIELDS.filter(field => fieldAppliesToProtocol(field, protocol)).map(field => field.path))
  return sessionOverridePaths(draft).filter(path => !rendered.has(path) && !(httpLike && path.startsWith(`${DEBUG_HEADER_MAP_PATH}.`)))
}

export interface PromotePreviewRow {
  path: string
  label: string
  /** The script's own value now, formatted (credentials hidden), or "Not set". */
  current: string
  /** The value promotion writes, formatted the same way. */
  next: string
}

export interface PromotePreviewGroup {
  groupId: CanonicalRuntimeGroupId | 'other'
  label: string
  rows: PromotePreviewRow[]
}

function scriptValueAt(config: ScriptConfig, path: string): unknown {
  const prefix = `${DEBUG_HEADER_MAP_PATH}.`
  if (path.startsWith(prefix)) return scriptDefaultHeaderValue(config, path.slice(prefix.length))
  const resolved = effectiveRuntimeValue(path, { script: config })
  return resolved.provenance === 'script' ? resolved.value : undefined
}

/**
 * What Promote would write, by canonical group in rail order: each promotable
 * path with the script's current value and the session's value, plus the
 * paths promotion leaves in the session (no script setting holds them).
 */
export function sessionPromotePreview(config: ScriptConfig, draft?: DebugSessionOverrideDraft): { groups: PromotePreviewGroup[]; skipped: string[]; count: number } {
  const { promoted, skipped } = promoteSessionOverrides(config, draft)
  const byGroup = new Map<CanonicalRuntimeGroupId | 'other', PromotePreviewRow[]>()
  for (const path of promoted) {
    const spec = DEBUG_OVERRIDE_FIELDS.find(field => field.path === path)
    const groupId = spec?.group ?? getCanonicalGroupForPath(path) ?? 'other'
    const current = scriptValueAt(config, path)
    const row: PromotePreviewRow = {
      path,
      label: spec?.label ?? effectiveRuntimeFieldLabel(path),
      current: current === undefined ? 'Not set' : formatOverrideEntryValue(path, current),
      next: formatOverrideEntryValue(path, overrideFieldValue(draft, path)),
    }
    byGroup.set(groupId, [...(byGroup.get(groupId) ?? []), row])
  }
  const order = (id: CanonicalRuntimeGroupId | 'other') => (id === 'other' ? Number.MAX_SAFE_INTEGER : CANONICAL_RUNTIME_GROUPS.findIndex(group => group.id === id))
  const groups = [...byGroup.entries()]
    .sort(([left], [right]) => order(left) - order(right))
    .map(([groupId, rows]) => ({ groupId, label: groupId === 'other' ? 'Other settings' : getCanonicalRuntimeGroup(groupId).label, rows }))
  return { groups, skipped, count: promoted.length }
}

