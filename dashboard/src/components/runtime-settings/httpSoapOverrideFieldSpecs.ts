import { runtimeConfigField } from '../../types/generated/runtimeConfigCatalog'
import { HTTP_VERSION_OPTIONS, formatHTTPVersion } from '../httpVersionModel'
import {
  AUTH_TYPE_OPTIONS,
  MAX_HTTP_CONNS_PER_HOST,
  MAX_HTTP_REDIRECTS,
  MAX_HTTP_TIMEOUT_MS,
  PROXY_MODE_OPTIONS,
  SOAP_PASSWORD_TYPE_OPTIONS,
  SOAP_VERSION_OPTIONS,
  TLS_VERSION_OPTIONS,
  type OverrideOption,
} from './scenarioOverrideOptions'

// The HTTP and SOAP override fields, one entry per pkg/dsl/config_catalog.go
// path the scenario editor and the debugger offer (catalog scopes scenario and
// debug). The scenario editor renders every entry without `editor` through the
// shared control (runtimeTabs/HttpSoapSpecOverrideFields), and the debugger
// builds its HTTP and SOAP session fields from the entries marked `debug`, so
// a field's control kind, options and bounds are stated once.
// httpSoapOverrideFieldSpecs.parity.test.ts checks the list against the
// catalog: a field the catalog adds fails until it has its one entry here.

/**
 * - text, url: a plain string leaf ("" clears to inherited).
 * - number: a whole number.
 * - select: one of `options`, with Inherit (and `explicitEmptyLabel` when set).
 * - tri: Inherit / Enabled / Disabled over a boolean.
 * - username: an identity the server may return masked.
 * - secret: a credential (stored values come back masked).
 * - list: a string list edited comma separated.
 * - map, object_list: edited only by the field's own editor.
 */
export type HttpSoapOverrideFieldKind = 'text' | 'url' | 'number' | 'select' | 'tri' | 'username' | 'secret' | 'list' | 'map' | 'object_list'

/** Where the scenario editor renders a field: an HTTP transport sub-tab or the SOAP tab. */
export type HttpSoapOverrideTab = 'request_defaults' | 'session_cache' | 'timeouts' | 'connection' | 'tls' | 'proxy' | 'authentication' | 'soap'

/**
 * The scenario editor's dedicated editors, for fields the shared control does
 * not cover (header lists, policy groups, the QUIC block, the host list, the
 * two-path cache toggle, the SOAP envelope and WS-Security block).
 */
export type HttpSoapOverrideEditor =
  | 'HttpRequestDefaultsEditor'
  | 'HTTPReplayPolicyFields'
  | 'HTTPQUICSettingsFields'
  | 'AuthHostsField'
  | 'HttpCacheToggle'
  | 'SoapOverrideTab'

export interface HttpSoapOverrideFieldSpec {
  /** Canonical override path (catalog path without `config.`). */
  path: string
  kind: HttpSoapOverrideFieldKind
  tab: HttpSoapOverrideTab
  /** Rendered by this dedicated editor rather than the shared control. */
  editor?: HttpSoapOverrideEditor
  options?: readonly OverrideOption[]
  min?: number
  max?: number
  /**
   * 0 and an empty entry return the field to inherited (omitempty ints where 0
   * is the engine default), so an override is at least `min`.
   */
  zeroInherits?: boolean
  /**
   * A select choice that overrides the path with the empty value, apart from
   * Inherit: auto-negotiate the HTTP version, no authentication.
   */
  explicitEmptyLabel?: string
  /** How an inherited select value reads in the Inherit choice (default: its option label). */
  formatInherited?: (value: string) => string
  enabledLabel?: string
  disabledLabel?: string
  /**
   * An example value, shown as a hint under the field. The placeholder always
   * says what the field inherits ("Inherit (not set)"), never an example that
   * reads like an inherited value.
   */
  example?: string
  /** A WS-Security UsernameToken leaf: an override needs a username on the token. */
  requiresUsernameToken?: boolean
  /** The debugger offers a session override for the field. */
  debug?: boolean
}

const HTTP_VERSION_OVERRIDE_OPTIONS: readonly OverrideOption[] = HTTP_VERSION_OPTIONS
  .filter(option => option.value !== '')
  .map(option => ({ value: option.value, label: option.label }))

// Timeouts and max connections per host are omitempty ints where 0 means the
// engine default (dsl.HTTPConfig); every upper bound is the one script
// validation enforces at run start (scenarioOverrideOptions.parity.test.ts ties
// the constants to the Go limits).
export const HTTP_SOAP_OVERRIDE_FIELD_SPECS: readonly HttpSoapOverrideFieldSpec[] = [
  // Request defaults
  { path: 'http.user_agent', kind: 'text', tab: 'request_defaults', editor: 'HttpRequestDefaultsEditor', debug: true },
  { path: 'http.accept_encoding', kind: 'text', tab: 'request_defaults', editor: 'HttpRequestDefaultsEditor' },
  { path: 'http.accept_language', kind: 'text', tab: 'request_defaults', editor: 'HttpRequestDefaultsEditor' },
  { path: 'http.default_headers', kind: 'map', tab: 'request_defaults', editor: 'HttpRequestDefaultsEditor' },
  { path: 'http.default_header_list', kind: 'object_list', tab: 'request_defaults', editor: 'HttpRequestDefaultsEditor' },
  { path: 'http.traceparent', kind: 'tri', tab: 'request_defaults', enabledLabel: 'Generate / propagate', disabledLabel: 'Disabled' },
  { path: 'http.traceparent_sampled', kind: 'tri', tab: 'request_defaults', enabledLabel: 'Sampled', disabledLabel: 'Not sampled' },
  // Session and cache
  { path: 'http.cookies_enabled', kind: 'tri', tab: 'session_cache', debug: true },
  { path: 'http.clear_cookies_per_iteration', kind: 'tri', tab: 'session_cache' },
  { path: 'http.cache_enabled', kind: 'tri', tab: 'session_cache', editor: 'HttpCacheToggle' },
  { path: 'http.cache_max_unused_iterations', kind: 'number', tab: 'session_cache', editor: 'HTTPReplayPolicyFields' },
  { path: 'http.cache_excluded_mime_types', kind: 'list', tab: 'session_cache', editor: 'HTTPReplayPolicyFields' },
  { path: 'http.html_parse_mode', kind: 'select', tab: 'session_cache', editor: 'HTTPReplayPolicyFields' },
  { path: 'http.html_excluded_mime_types', kind: 'list', tab: 'session_cache', editor: 'HTTPReplayPolicyFields' },
  { path: 'http.legacy_html_checks', kind: 'tri', tab: 'session_cache', editor: 'HTTPReplayPolicyFields' },
  { path: 'http.aura_recorded_failures', kind: 'select', tab: 'session_cache', editor: 'HTTPReplayPolicyFields' },
  { path: 'http.max_meta_refresh', kind: 'number', tab: 'session_cache', editor: 'HTTPReplayPolicyFields' },
  { path: 'http.http_errors_as_warnings', kind: 'tri', tab: 'session_cache', editor: 'HTTPReplayPolicyFields' },
  { path: 'http.fail_noncritical_resources', kind: 'tri', tab: 'session_cache', editor: 'HTTPReplayPolicyFields' },
  { path: 'http.resource_timeout_as_warning', kind: 'tri', tab: 'session_cache', editor: 'HTTPReplayPolicyFields' },
  { path: 'http.content_check_error_limit', kind: 'number', tab: 'session_cache', editor: 'HTTPReplayPolicyFields' },
  // Timeouts
  { path: 'http.page_timeout_ms', kind: 'number', tab: 'timeouts', editor: 'HTTPReplayPolicyFields' },
  { path: 'http.challenge_delay_ms', kind: 'number', tab: 'timeouts', editor: 'HTTPReplayPolicyFields' },
  { path: 'http.connect_timeout_ms', kind: 'number', tab: 'timeouts', min: 1, max: MAX_HTTP_TIMEOUT_MS, zeroInherits: true, debug: true },
  { path: 'http.request_timeout_ms', kind: 'number', tab: 'timeouts', min: 1, max: MAX_HTTP_TIMEOUT_MS, zeroInherits: true, debug: true },
  { path: 'http.tls_timeout_ms', kind: 'number', tab: 'timeouts', min: 1, max: MAX_HTTP_TIMEOUT_MS, zeroInherits: true, debug: true },
  { path: 'http.idle_timeout_ms', kind: 'number', tab: 'timeouts', min: 1, max: MAX_HTTP_TIMEOUT_MS, zeroInherits: true, debug: true },
  // Connection
  { path: 'http.ip_version', kind: 'select', tab: 'connection', editor: 'HTTPReplayPolicyFields' },
  { path: 'http.dns_cache', kind: 'tri', tab: 'connection', editor: 'HTTPReplayPolicyFields' },
  { path: 'http.receive_buffer_bytes', kind: 'number', tab: 'connection', editor: 'HTTPReplayPolicyFields' },
  {
    path: 'http.version',
    kind: 'select',
    tab: 'connection',
    options: HTTP_VERSION_OVERRIDE_OPTIONS,
    explicitEmptyLabel: HTTP_VERSION_OPTIONS[0].label,
    formatInherited: formatHTTPVersion,
    debug: true,
  },
  { path: 'http.quic.handshake_timeout_ms', kind: 'number', tab: 'connection', editor: 'HTTPQUICSettingsFields' },
  { path: 'http.quic.max_idle_timeout_ms', kind: 'number', tab: 'connection', editor: 'HTTPQUICSettingsFields' },
  { path: 'http.quic.keep_alive_ms', kind: 'number', tab: 'connection', editor: 'HTTPQUICSettingsFields' },
  { path: 'http.quic.alt_svc_cache', kind: 'select', tab: 'connection', editor: 'HTTPQUICSettingsFields' },
  { path: 'http.quic.broken_ttl_ms', kind: 'number', tab: 'connection', editor: 'HTTPQUICSettingsFields' },
  { path: 'http.max_conns_per_host', kind: 'number', tab: 'connection', min: 1, max: MAX_HTTP_CONNS_PER_HOST, debug: true },
  { path: 'http.max_idle_conns', kind: 'number', tab: 'connection', min: 0 },
  { path: 'http.max_redirects', kind: 'number', tab: 'connection', min: 0, max: MAX_HTTP_REDIRECTS, debug: true },
  { path: 'http.keep_alive', kind: 'tri', tab: 'connection', debug: true },
  // TLS
  { path: 'http.tls.min_version', kind: 'select', tab: 'tls', options: TLS_VERSION_OPTIONS, debug: true },
  { path: 'http.tls.max_version', kind: 'select', tab: 'tls', options: TLS_VERSION_OPTIONS, debug: true },
  { path: 'http.tls.client_cert_file', kind: 'text', tab: 'tls' },
  { path: 'http.tls.client_key_file', kind: 'text', tab: 'tls' },
  { path: 'http.tls.ca_cert_file', kind: 'text', tab: 'tls' },
  { path: 'http.tls.insecure_skip_verify', kind: 'tri', tab: 'tls', debug: true },
  // Proxy. Proxy mode offers PAC script, which validation refuses without a PAC URL.
  { path: 'http.proxy_mode', kind: 'select', tab: 'proxy', options: PROXY_MODE_OPTIONS, debug: true },
  { path: 'http.proxy.pac_url', kind: 'url', tab: 'proxy', debug: true },
  { path: 'http.proxy.url', kind: 'text', tab: 'proxy', example: 'http://proxy.example.test:8080', debug: true },
  { path: 'http.proxy.username', kind: 'username', tab: 'proxy', debug: true },
  { path: 'http.proxy.password', kind: 'secret', tab: 'proxy', debug: true },
  { path: 'http.proxy.no_proxy', kind: 'list', tab: 'proxy', example: 'localhost, 127.0.0.1' },
  // Authentication
  { path: 'http.auth.type', kind: 'select', tab: 'authentication', options: AUTH_TYPE_OPTIONS, explicitEmptyLabel: 'None', debug: true },
  { path: 'http.auth.username', kind: 'username', tab: 'authentication', debug: true },
  { path: 'http.auth.password', kind: 'secret', tab: 'authentication', debug: true },
  { path: 'http.auth.token', kind: 'secret', tab: 'authentication', debug: true },
  { path: 'http.auth.domain', kind: 'text', tab: 'authentication', example: 'CORP (the NTLM or Negotiate domain)', debug: true },
  { path: 'http.auth.hosts', kind: 'list', tab: 'authentication', editor: 'AuthHostsField' },
  // SOAP
  { path: 'soap.version', kind: 'select', tab: 'soap', editor: 'SoapOverrideTab', options: SOAP_VERSION_OPTIONS, debug: true },
  { path: 'soap.namespaces', kind: 'map', tab: 'soap', editor: 'SoapOverrideTab' },
  { path: 'soap.ws_security.username_token.username', kind: 'username', tab: 'soap', editor: 'SoapOverrideTab', debug: true },
  { path: 'soap.ws_security.username_token.password', kind: 'secret', tab: 'soap', editor: 'SoapOverrideTab', debug: true },
  {
    path: 'soap.ws_security.username_token.password_type',
    kind: 'select',
    tab: 'soap',
    editor: 'SoapOverrideTab',
    options: SOAP_PASSWORD_TYPE_OPTIONS,
    requiresUsernameToken: true,
    debug: true,
  },
  { path: 'soap.ws_security.username_token.nonce', kind: 'tri', tab: 'soap', editor: 'SoapOverrideTab', requiresUsernameToken: true, debug: true },
  { path: 'soap.ws_security.username_token.created', kind: 'tri', tab: 'soap', editor: 'SoapOverrideTab', requiresUsernameToken: true, debug: true },
  // Validation sets no upper bound on the timestamp lifetime.
  { path: 'soap.ws_security.timestamp.ttl_seconds', kind: 'number', tab: 'soap', editor: 'SoapOverrideTab', min: 1, debug: true },
  { path: 'soap.fault_handling.fail_on_fault', kind: 'tri', tab: 'soap', editor: 'SoapOverrideTab', debug: true },
]

const SPECS_BY_PATH: ReadonlyMap<string, HttpSoapOverrideFieldSpec> = new Map(
  HTTP_SOAP_OVERRIDE_FIELD_SPECS.map(spec => [spec.path, spec]),
)

/** The spec of an HTTP or SOAP override path (the config. prefix is optional). */
export function httpSoapOverrideFieldSpec(path: string): HttpSoapOverrideFieldSpec | undefined {
  return SPECS_BY_PATH.get(path.replace(/^config\./, ''))
}

/** The spec of a path this module lists; a missing one is a programming error. */
export function requireHttpSoapOverrideFieldSpec(path: string): HttpSoapOverrideFieldSpec {
  const spec = httpSoapOverrideFieldSpec(path)
  if (!spec) throw new Error(`${path} has no HTTP/SOAP override field spec`)
  return spec
}

/** The specs the scenario editor renders with the shared control on one tab, in list order. */
export function httpSoapSharedControlPaths(tab: HttpSoapOverrideTab): string[] {
  return HTTP_SOAP_OVERRIDE_FIELD_SPECS.filter(spec => spec.tab === tab && !spec.editor).map(spec => spec.path)
}

/** A tri-state's value when no layer sets it: the catalog's engine default. */
export function httpSoapSpecDefaultOn(path: string): boolean {
  return runtimeConfigField(`config.${path}`)?.default === true
}
