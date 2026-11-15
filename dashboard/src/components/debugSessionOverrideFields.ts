import type { CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'
import {
  AUTH_TYPE_OPTIONS,
  LOG_MAX_RESPONSE_BYTES,
  PROXY_MODE_OPTIONS,
  RETRY_BACKOFF_OPTIONS,
  SOAP_PASSWORD_TYPE_OPTIONS,
  SOAP_VERSION_OPTIONS,
  THINK_TIME_TYPE_OPTIONS,
  TLS_VERSION_OPTIONS,
  type OverrideOption,
} from './runtime-settings/scenarioOverrideOptions'
import { HTTP_VERSION_OPTIONS } from './httpVersionModel'
import { isHTTPFamilyProtocol, overrideFieldValue } from './runtimeSettingsModel'
import { sessionOverridePaths, type DebugSessionOverrideDraft } from './debugSessionOverrides'
import { runtimeConfigField, runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'

// The fields the debugger's session runtime overrides editor offers, by
// canonical group. Kept apart from debugSessionOverrides.ts so this table and
// its option lists load with the lazy editor, not with the ScriptEditor chunk.

/** 'presence' is an on/off for a block whose presence is the setting (the SOAP
 * timestamp): on writes the block, off lists the path with no value. */
export type DebugOverrideFieldKind = 'text' | 'url' | 'number' | 'select' | 'tri' | 'secret' | 'username' | 'presence'

export interface DebugOverrideFieldSpec {
  path: string
  label: string
  kind: DebugOverrideFieldKind
  group: CanonicalRuntimeGroupId
  /** 'http' = HTTP-like protocols only; 'soap' = SOAP only; unset = every protocol. */
  scope?: 'http' | 'soap'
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

const HTTP_VERSION_OVERRIDE_OPTIONS: readonly OverrideOption[] = HTTP_VERSION_OPTIONS
  .filter(option => option.value !== '')
  .map(option => ({ value: option.value, label: option.label }))

// Timeouts and max connections per host are omitempty ints where 0 means the
// engine default (dsl.HTTPConfig), so an override starts at 1.
// A row without a catalog path (the SOAP timestamp presence switch) names its
// own label and group.
const AUTHORED_DEBUG_OVERRIDE_FIELDS: readonly (Omit<DebugOverrideFieldSpec, 'label' | 'group'> & Partial<Pick<DebugOverrideFieldSpec, 'label' | 'group'>>)[] = [
  { path: 'base_url', kind: 'url' },
  { path: 'http.user_agent', kind: 'text', scope: 'http' },
  { path: 'think_time.type', kind: 'select', options: THINK_TIME_TYPE_OPTIONS },
  { path: 'think_time.mean_ms', kind: 'number', min: 0 },
  { path: 'think_time.min_ms', kind: 'number', min: 0 },
  { path: 'think_time.max_ms', kind: 'number', min: 0 },
  { path: 'think_time.multiplier', kind: 'number', min: 0, decimal: true },
  { path: 'think_time.limit_ms', kind: 'number', min: 0 },
  { path: 'http.version', kind: 'select', scope: 'http', options: HTTP_VERSION_OVERRIDE_OPTIONS, explicitEmptyLabel: HTTP_VERSION_OPTIONS[0].label },
  { path: 'http.request_timeout_ms', kind: 'number', scope: 'http', min: 1 },
  { path: 'http.connect_timeout_ms', kind: 'number', scope: 'http', min: 1 },
  { path: 'http.tls_timeout_ms', kind: 'number', scope: 'http', min: 1 },
  { path: 'http.idle_timeout_ms', kind: 'number', scope: 'http', min: 1 },
  { path: 'http.max_conns_per_host', kind: 'number', scope: 'http', min: 1 },
  { path: 'http.keep_alive', kind: 'tri', scope: 'http' },
  { path: 'http.tls.min_version', kind: 'select', scope: 'http', options: TLS_VERSION_OPTIONS },
  { path: 'http.tls.max_version', kind: 'select', scope: 'http', options: TLS_VERSION_OPTIONS },
  { path: 'http.tls.insecure_skip_verify', kind: 'tri', scope: 'http' },
  { path: 'http.proxy_mode', kind: 'select', scope: 'http', options: PROXY_MODE_OPTIONS },
  { path: 'http.proxy.url', kind: 'text', scope: 'http' },
  // Proxy mode offers PAC script, which validation refuses without a PAC URL.
  { path: 'http.proxy.pac_url', kind: 'url', scope: 'http' },
  { path: 'http.proxy.username', kind: 'username', scope: 'http' },
  { path: 'http.proxy.password', kind: 'secret', scope: 'http' },
  { path: 'http.auth.type', kind: 'select', scope: 'http', options: AUTH_TYPE_OPTIONS, explicitEmptyLabel: 'None' },
  { path: 'http.auth.username', kind: 'username', scope: 'http' },
  { path: 'http.auth.password', kind: 'secret', scope: 'http' },
  { path: 'http.auth.token', kind: 'secret', scope: 'http' },
  { path: 'http.auth.domain', kind: 'text', scope: 'http' },
  { path: 'soap.ws_security.username_token.username', kind: 'username', scope: 'soap' },
  { path: 'soap.ws_security.username_token.password', kind: 'secret', scope: 'soap' },
  { path: 'soap.ws_security.username_token.password_type', kind: 'select', scope: 'soap', options: SOAP_PASSWORD_TYPE_OPTIONS },
  { path: 'soap.ws_security.timestamp', label: 'WS-Security timestamp', kind: 'presence', group: 'security_proxy_auth', scope: 'soap' },
  { path: 'soap.ws_security.timestamp.ttl_seconds', kind: 'number', scope: 'soap', min: 1 },
  { path: 'http.max_redirects', kind: 'number', scope: 'http', min: 0 },
  { path: 'http.cookies_enabled', kind: 'tri', scope: 'http' },
  { path: 'soap.version', kind: 'select', scope: 'soap', options: SOAP_VERSION_OPTIONS },
  { path: 'soap.fault_handling.fail_on_fault', kind: 'tri', scope: 'soap' },
  { path: 'error_handling.max_retries', kind: 'number', min: 0 },
  { path: 'error_handling.retry_delay_ms', kind: 'number', min: 0 },
  { path: 'error_handling.retry_backoff', kind: 'select', options: RETRY_BACKOFF_OPTIONS },
  { path: 'error_handling.snapshot_on_error', kind: 'tri', group: 'errors_logging_diagnostics' },
  { path: 'log.on_error_only', kind: 'tri', group: 'errors_logging_diagnostics' },
  { path: 'log.max_response_bytes', kind: 'number', min: 0, max: LOG_MAX_RESPONSE_BYTES },
]

// Each field takes its label (unit included) and canonical group from the
// generated config catalog, so the debugger, the group editor and the run
// report call one field the same thing and file it in the same group.
export const DEBUG_OVERRIDE_FIELDS: readonly DebugOverrideFieldSpec[] = AUTHORED_DEBUG_OVERRIDE_FIELDS.map(spec => {
  const field = runtimeConfigField(spec.path)
  if (!field) {
    if (spec.label && spec.group) return { ...spec, label: spec.label, group: spec.group }
    throw new Error(`debug override field ${spec.path} is not a config catalog path`)
  }
  return { ...spec, label: runtimeConfigFieldDisplayLabel(spec.path)!, group: field.group }
})

/** The header map whose keys the editor overrides one at a time (http.default_headers.NAME). */
export const DEBUG_HEADER_MAP_PATH = 'http.default_headers'

export function isDebugHttpLikeProtocol(protocol?: string): boolean {
  return isHTTPFamilyProtocol((protocol || '').trim() || 'http')
}

/** The fields a group offers for a protocol. */
export function debugOverrideFieldsFor(group: CanonicalRuntimeGroupId, protocol?: string): DebugOverrideFieldSpec[] {
  const httpLike = isDebugHttpLikeProtocol(protocol)
  const soap = (protocol || '').trim().toLowerCase() === 'soap'
  return DEBUG_OVERRIDE_FIELDS.filter(field => field.group === group
    && (field.scope === undefined || (field.scope === 'http' ? httpLike : soap)))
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
  const rendered = new Set(DEBUG_OVERRIDE_FIELDS.filter(field => field.scope === undefined || (field.scope === 'http' ? httpLike : (protocol || '').toLowerCase() === 'soap')).map(field => field.path))
  return sessionOverridePaths(draft).filter(path => !rendered.has(path) && !(httpLike && path.startsWith(`${DEBUG_HEADER_MAP_PATH}.`)))
}
