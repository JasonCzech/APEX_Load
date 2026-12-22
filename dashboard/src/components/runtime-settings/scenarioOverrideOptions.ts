// Fixed option values the scenario and group override editor offers. Each list
// is what pkg/dsl/validate.go (and catalog_soap_validation.go) accepts for the
// path; scenarioOverrideOptions.parity.test.ts reads pkg/dsl/config_catalog.go
// so a list cannot drift from the backend contract.

import { PROTOCOL_RUNTIME_SELECT_OPTIONS } from '../protocolRuntimeOptions'
import { ALT_SVC_CACHE_OPTIONS } from '../httpQUICModel'
import { HTTP_VERSION_OPTIONS } from '../httpVersionModel'
import { runtimeConfigField } from '../../types/generated/runtimeConfigCatalog'

export interface OverrideOption {
  value: string
  label: string
}

export const THINK_TIME_TYPE_OPTIONS: readonly OverrideOption[] = [
  { value: 'none', label: 'None' },
  { value: 'fixed', label: 'Fixed' },
  { value: 'recorded', label: 'Replay think time as recorded' },
  { value: 'random_percentage', label: 'Random percentage of recorded think time' },
  { value: 'gaussian', label: 'Gaussian' },
  { value: 'uniform', label: 'Uniform' },
  { value: 'exponential', label: 'Exponential' },
]

export const THINK_TIME_DISTRIBUTION_OPTIONS: readonly OverrideOption[] = [
  { value: 'uniform', label: 'Uniform' },
  { value: 'exponential', label: 'Exponential' },
]

export const PACING_TYPE_OPTIONS: readonly OverrideOption[] = [
  { value: 'none', label: 'None' },
  { value: 'fixed_delay', label: 'Fixed delay' },
  { value: 'random_delay', label: 'Random delay' },
  { value: 'fixed_interval', label: 'Fixed interval' },
  { value: 'random_interval', label: 'Random interval' },
  { value: 'tps', label: 'Target TPS' },
  { value: 'quota', label: 'Quota only (no iteration pacing)' },
]

export const ARRIVAL_PROCESS_OPTIONS: readonly OverrideOption[] = [
  { value: 'uniform', label: 'Uniform' },
  { value: 'poisson', label: 'Poisson' },
  { value: 'gamma', label: 'Gamma' },
]

export const TERMINATION_MODE_OPTIONS: readonly OverrideOption[] = [
  { value: 'duration', label: 'Duration' },
  { value: 'iterations', label: 'Iterations' },
]

export const RETRY_BACKOFF_OPTIONS: readonly OverrideOption[] = [
  { value: 'fixed', label: 'Fixed' },
  { value: 'exponential', label: 'Exponential' },
  { value: 'retry_after', label: 'Server Retry-After' },
]

/** pkg/dsl validateErrorHandlingResourceIssues: retry_on entries. */
export const RETRY_ON_OPTIONS: readonly OverrideOption[] = [
  { value: '429', label: '429 Too Many Requests' },
  { value: '5xx', label: '5xx server errors' },
  { value: 'timeout', label: 'Timeouts' },
  { value: 'network', label: 'Network errors' },
]

export const TLS_VERSION_OPTIONS: readonly OverrideOption[] = [
  { value: '1.0', label: '1.0' },
  { value: '1.1', label: '1.1' },
  { value: '1.2', label: '1.2' },
  { value: '1.3', label: '1.3' },
]

export const SOAP_VERSION_OPTIONS: readonly OverrideOption[] = [
  { value: '1.1', label: 'SOAP 1.1' },
  { value: '1.2', label: 'SOAP 1.2' },
]

export const SOAP_PASSWORD_TYPE_OPTIONS: readonly OverrideOption[] = [
  { value: 'text', label: 'Text' },
  { value: 'digest', label: 'Digest' },
]

/** HTTP proxy modes, with one wording on the Author, scenario and debugger surfaces. */
export const PROXY_MODE_OPTIONS: readonly OverrideOption[] = [
  { value: 'none', label: 'No proxy' },
  { value: 'system', label: 'System / environment proxy' },
  { value: 'pac', label: 'PAC script' },
  { value: 'custom', label: 'Custom proxy' },
]

/**
 * A stored proxy mode as the engine reads it (applyProxy in
 * pkg/protocol/http/config.go): case and surrounding spaces do not matter.
 */
export function normalizedProxyMode(mode: unknown): string {
  return typeof mode === 'string' ? mode.trim().toLowerCase() : ''
}

/** The stored mode when the engine does not know it. The engine then uses no proxy. */
export function unknownProxyMode(mode: unknown): string {
  const known = normalizedProxyMode(mode)
  return known === '' || PROXY_MODE_OPTIONS.some(option => option.value === known) ? '' : String(mode).trim()
}

/**
 * The Author view's option for an unset proxy mode, naming what applies: the
 * script's own proxy URL, else the fleet default (applyProxy in
 * pkg/protocol/http/config.go). An unknown default is not guessed.
 */
export function unsetProxyModeLabel(hasProxyURL: boolean, fleetDefault: 'none' | 'system' | undefined): string {
  if (hasProxyURL) return 'Default (custom proxy URL)'
  if (fleetDefault === 'system') return 'Default (system proxy)'
  if (fleetDefault === 'none') return 'Default (no proxy)'
  return 'Default'
}

/** HTTP authentication schemes; "None" (the explicit empty value) is offered apart from these. */
export const AUTH_TYPE_OPTIONS: readonly OverrideOption[] = [
  { value: 'basic', label: 'Basic' },
  { value: 'bearer', label: 'Bearer token' },
  { value: 'digest', label: 'Digest' },
  { value: 'ntlm', label: 'NTLM' },
  { value: 'negotiate', label: 'Negotiate (NTLM)' },
  { value: 'negotiate_any', label: 'Any challenge (Basic, Digest, NTLM, Negotiate)' },
]

export const IP_VERSION_OPTIONS: readonly OverrideOption[] = [
  { value: 'auto', label: 'Automatic' },
  { value: 'ipv4', label: 'IPv4' },
  { value: 'ipv6', label: 'IPv6' },
]

export const LOG_LEVEL_OPTIONS: readonly OverrideOption[] = [
  { value: 'disabled', label: 'Disabled' },
  { value: 'standard', label: 'Standard' },
  { value: 'extended', label: 'Extended' },
]

/** Automatic transaction wrapping; the editor's Inherit is the empty value. */
export const AUTO_TRANSACTIONS_OPTIONS: readonly OverrideOption[] = [
  { value: 'none', label: 'None' },
  { value: 'per_action', label: 'Per action' },
  { value: 'per_iteration', label: 'Per iteration' },
]

/** Action block scheduling preserved from an import (it does not change execution order). */
export const BLOCK_SCHEDULING_OPTIONS: readonly OverrideOption[] = [
  { value: 'sequential', label: 'Sequential' },
  { value: 'random', label: 'Random' },
  { value: 'percentage', label: 'Percentage' },
]

export const WORKLOAD_MODEL_OPTIONS: readonly OverrideOption[] = [
  { value: 'closed', label: 'Closed' },
  { value: 'open', label: 'Open' },
]

/** Browser device presets; the WebKit-only devices say so. */
export const BROWSER_DEVICE_PROFILE_OPTIONS: readonly OverrideOption[] = [
  { value: 'desktop_1080p', label: 'desktop_1080p' },
  { value: 'galaxy_s24', label: 'galaxy_s24' },
  { value: 'pixel_8', label: 'pixel_8' },
  { value: 'ipad_air', label: 'ipad_air (WebKit)' },
  { value: 'iphone_15_pro', label: 'iphone_15_pro (WebKit)' },
  { value: 'iphone_se', label: 'iphone_se (WebKit)' },
]

export const BROWSER_ORIENTATION_OPTIONS: readonly OverrideOption[] = [
  { value: 'portrait', label: 'Portrait' },
  { value: 'landscape', label: 'Landscape' },
]

/** Script validation accepts only Chromium and WebKit. */
export const BROWSER_ENGINE_OPTIONS: readonly OverrideOption[] = [
  { value: 'chromium', label: 'Chromium' },
  { value: 'webkit', label: 'WebKit' },
]

export const BROWSER_CAPTURE_SCREENSHOTS_OPTIONS: readonly OverrideOption[] = [
  { value: 'off', label: 'Off' },
  { value: 'on_error', label: 'On error' },
  { value: 'per_action', label: 'Per action' },
]

export const BROWSER_DOWNLOAD_RESOURCES_OPTIONS: readonly OverrideOption[] = [
  { value: 'none', label: 'HTML only' },
  { value: 'recorded', label: 'Recorded resources' },
  { value: 'all', label: 'All resources' },
]

/** HTTP-transport browser emulation; the empty mode is the engine default. */
export const BROWSER_EMULATION_MODE_OPTIONS: readonly OverrideOption[] = [
  { value: 'specific', label: 'Specific browser' },
  { value: 'custom', label: 'Custom browser' },
]

export const BROWSER_QUIC_OPTIONS: readonly OverrideOption[] = [
  { value: 'auto', label: 'Browser default' },
  { value: 'off', label: 'Off (launch with QUIC disabled)' },
]

/**
 * The catalog maximum of a path (its DSL jsonschema maximum). A bound the
 * catalog carries is read from it; a missing one is a catalog change the
 * parity tests report, so it fails loudly instead of falling back.
 */
function catalogMax(path: string): number {
  const max = runtimeConfigField(path)?.max
  if (max === undefined) throw new Error(`runtime config catalog states no maximum for ${path}`)
  return max
}

/** pkg/dsl validate: config.log.max_response_bytes must be between 0 and the catalog maximum. */
export const LOG_MAX_RESPONSE_BYTES = catalogMax('config.log.max_response_bytes')
// The HTTP transport limits and the gamma burstiness bound have no catalog
// maximum (pkg/protocol/httpcontract and pkg/dsl validate state them); the
// parity test binds each to its Go source and checks the catalog still lacks one.
/** pkg/protocol/httpcontract MaxConfiguredTimeout (1 h): config.http.*_timeout_ms upper bound. */
export const MAX_HTTP_TIMEOUT_MS = 3600000
/** pkg/protocol/httpcontract MaxConfiguredConnsPerHost: config.http.max_conns_per_host upper bound. */
export const MAX_HTTP_CONNS_PER_HOST = 256
/** pkg/protocol/httpcontract MaxConfiguredRedirects: config.http.max_redirects upper bound. */
export const MAX_HTTP_REDIRECTS = 50
/** pkg/dsl MaxConfiguredProtocolTimeoutMS: think-time and retry-delay milliseconds upper bound, from the catalog. */
export const MAX_PROTOCOL_TIMEOUT_MS = catalogMax('config.think_time.mean_ms')
/** pkg/dsl MaxErrorRetries: config.error_handling.max_retries upper bound, from the catalog. */
export const MAX_ERROR_RETRIES = catalogMax('config.error_handling.max_retries')
/** pkg/dsl validate: think_time.min_percent and max_percent at most 100 * MaxThinkTimeMultiplier, from the catalog. */
export const MAX_THINK_TIME_PERCENT = catalogMax('config.think_time.min_percent')
/** pkg/dsl validate: pacing.burstiness above 0 and at most 1000 for gamma arrivals. */
export const MAX_ARRIVAL_BURSTINESS = 1000

/**
 * What burstiness does: the engine uses it as the gamma shape k, so the gap
 * variance is 1/k of a Poisson process's (pkg/engine/arrival_process.go).
 */
export const ARRIVAL_BURSTINESS_HELP = '1.0 matches Poisson; values below 1 make arrivals burstier, values above 1 make them more regular.'

/** The select options by DSL config path, for the catalog parity test. */
export const SCENARIO_OVERRIDE_SELECT_OPTIONS: Readonly<Record<string, readonly OverrideOption[]>> = {
  'config.think_time.type': THINK_TIME_TYPE_OPTIONS,
  'config.think_time.distribution': THINK_TIME_DISTRIBUTION_OPTIONS,
  'config.pacing.type': PACING_TYPE_OPTIONS,
  'config.pacing.arrival_process': ARRIVAL_PROCESS_OPTIONS,
  'config.run_logic.termination_mode': TERMINATION_MODE_OPTIONS,
  'config.error_handling.retry_backoff': RETRY_BACKOFF_OPTIONS,
  'config.error_handling.retry_on': RETRY_ON_OPTIONS,
  'config.http.tls.min_version': TLS_VERSION_OPTIONS,
  'config.http.tls.max_version': TLS_VERSION_OPTIONS,
  'config.soap.version': SOAP_VERSION_OPTIONS,
  'config.soap.ws_security.username_token.password_type': SOAP_PASSWORD_TYPE_OPTIONS,
  'config.http.proxy_mode': PROXY_MODE_OPTIONS,
  'config.http.auth.type': AUTH_TYPE_OPTIONS,
  'config.log.level': LOG_LEVEL_OPTIONS,
  'config.run_logic.auto_transactions': AUTO_TRANSACTIONS_OPTIONS,
  'config.run_logic.workload_model': WORKLOAD_MODEL_OPTIONS,
  'config.run_logic.block_scheduling': BLOCK_SCHEDULING_OPTIONS,
  'config.browser.device_profile': BROWSER_DEVICE_PROFILE_OPTIONS,
  'config.browser.orientation': BROWSER_ORIENTATION_OPTIONS,
  'config.browser.engine': BROWSER_ENGINE_OPTIONS,
  'config.browser.capture_screenshots': BROWSER_CAPTURE_SCREENSHOTS_OPTIONS,
  'config.browser.download_resources': BROWSER_DOWNLOAD_RESOURCES_OPTIONS,
  'config.browser.quic': BROWSER_QUIC_OPTIONS,
  'config.browser_emulation.mode': BROWSER_EMULATION_MODE_OPTIONS,
}

/**
 * Selects whose options another module owns (the HTTP version policy, IP
 * family, Alt-Svc cache scope), so import review names their values the way
 * Author and the override editor do.
 */
const SHARED_SELECT_OPTION_LABELS: Readonly<Record<string, readonly OverrideOption[]>> = {
  'config.http.version': HTTP_VERSION_OPTIONS.filter(option => option.value !== ''),
  'config.http.ip_version': IP_VERSION_OPTIONS,
  'config.http.quic.alt_svc_cache': ALT_SVC_CACHE_OPTIONS,
}

const SELECT_OPTION_LABELS: ReadonlyMap<string, string> = new Map(
  [...Object.entries(SCENARIO_OVERRIDE_SELECT_OPTIONS), ...Object.entries(PROTOCOL_RUNTIME_SELECT_OPTIONS), ...Object.entries(SHARED_SELECT_OPTION_LABELS)].flatMap(([path, options]) =>
    (options as readonly OverrideOption[]).map(option => [`${path.replace(/^config\./, '')}:${option.value}`, option.label] as [string, string])),
)

/**
 * The one label a select value carries on every surface (Author, scenario
 * override, debugger, import review), or undefined when no editor offers it.
 * The config. prefix is optional.
 */
export function runtimeSelectOptionLabel(path: string, value: string): string | undefined {
  return SELECT_OPTION_LABELS.get(`${path.replace(/^config\./, '')}:${value}`)
}
