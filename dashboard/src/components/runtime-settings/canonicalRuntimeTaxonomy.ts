import type { ScriptConfig } from '../../types/scripts'
import { RUNTIME_CONFIG_FIELDS, RUNTIME_CONFIG_GROUPS, runtimeConfigGroupLabel, type RuntimeConfigGroupId } from '../../types/generated/runtimeConfigCatalog'
import { inheritedHTTPActionVersion } from '../httpVersionModel'
import { isBrowserSharedRuntimePath } from './browserSharedRuntimePaths'
import {
  httpTransportTabIsAvailable,
  runtimeSettingsSectionIsAvailable,
} from '../scriptEditorRuntimeSettingsModel'
import type {
  HTTPTransportTabId,
  RuntimeProtocolContext,
  RuntimeSettingsSectionId,
} from '../scriptEditorRuntimeSettingsModel'

/** The canonical group ids, generated from pkg/dsl/config_catalog.go. */
export type CanonicalRuntimeGroupId = RuntimeConfigGroupId

/** The catalog scopes a runtime setting can appear in (pkg/dsl config catalog Scopes). */
export type RuntimeSettingsEditorMode = 'author' | 'import' | 'debug' | 'scenario'

/**
 * The surfaces that mount the canonical editor shell or its group rail. Import
 * review is a catalog scope with its own grouped table, not a rail surface.
 */
export const RUNTIME_SETTINGS_SURFACE_MODES = ['author', 'debug', 'scenario'] as const satisfies readonly RuntimeSettingsEditorMode[]
export type RuntimeSettingsSurfaceMode = (typeof RUNTIME_SETTINGS_SURFACE_MODES)[number]

/** Where an effective runtime value comes from on the scenario and debug surfaces. */
export type RuntimeValueProvenance =
  | 'group_override'
  | 'scenario_default'
  | 'script'
  | 'engine_default'
  | 'session_override'

export const RUNTIME_VALUE_PROVENANCE_LABELS: Readonly<Record<RuntimeValueProvenance, string>> = {
  session_override: 'Session override',
  group_override: 'Group override',
  scenario_default: 'Scenario default',
  script: 'Script default',
  engine_default: 'Engine default',
}

/** Provenance kinds that replace the script's own value. */
export function isOverrideProvenance(provenance: RuntimeValueProvenance): boolean {
  return provenance === 'group_override' || provenance === 'scenario_default' || provenance === 'session_override'
}

/**
 * The slice of a GET /api/v1/dsl/config-catalog field this module consumes.
 * The backend catalog (pkg/dsl/config_catalog.go) is the source of truth for
 * path→group; CANONICAL_RUNTIME_GROUPS[].configPaths is the offline fallback
 * and is parity-tested against it.
 */
export interface CanonicalCatalogFieldRef {
  path: string
  group: string
  label?: string
}

export interface CanonicalRuntimeFieldMeta {
  path: string
  label: string
  groupId: CanonicalRuntimeGroupId
  sectionId: RuntimeSettingsSectionId
  httpTransportTab?: HTTPTransportTabId
  protocols?: readonly string[]
  modes: readonly RuntimeSettingsEditorMode[]
  readOnlyCompatibility?: boolean
}

export interface CanonicalRuntimeGroupDefinition {
  id: CanonicalRuntimeGroupId
  label: string
  description: string
  defaultSectionId: RuntimeSettingsSectionId
  defaultHttpTransportTab?: HTTPTransportTabId
  sectionIds: readonly RuntimeSettingsSectionId[]
  httpTransportTabs?: readonly HTTPTransportTabId[]
  configPaths: readonly string[]
  modes: readonly RuntimeSettingsEditorMode[]
}

const ALL_EDITOR_MODES: readonly RuntimeSettingsEditorMode[] = [
  'author',
  'import',
  'debug',
  'scenario',
]

const HTTP_LIKE_PROTOCOLS: readonly string[] = [
  'http',
  'http/1.1',
  'http/2',
  'http/3',
  'https',
  'soap',
  'browser',
  'java_http',
]

const HTTP_SCRIPT_PROTOCOLS: readonly string[] = [
  'http',
  'http/1.1',
  'http/2',
  'http/3',
  'https',
]

export const CANONICAL_RUNTIME_GROUP_IDS: readonly CanonicalRuntimeGroupId[] = RUNTIME_CONFIG_GROUPS.map(group => group.id)

export const CANONICAL_RUNTIME_GROUPS: readonly CanonicalRuntimeGroupDefinition[] = [
  {
    id: 'target_identity',
    label: runtimeConfigGroupLabel('target_identity'),
    description:
      'Base URL, protocol identity, native service bindings, script metadata, and read-only JMeter and sampler schedule metadata.',
    defaultSectionId: 'script_config',
    // A JMS script's broker URL, message VPN, destination and client ID (target
    // fields in the catalog) live in its JMS section, the one place they render.
    sectionIds: ['script_config', 'imported_source', 'jms'],
    configPaths: [
      'base_url',
      'native_services',
      'jmeter',
      'sampler_schedules',
      'script.name',
      'script.version',
      'script.protocol',
      'script.metadata',
    ],
    modes: ALL_EDITOR_MODES,
  },
  {
    id: 'run_logic_pacing',
    label: runtimeConfigGroupLabel('run_logic_pacing'),
    description:
      'VUsers iteration limits, termination mode, run blocks and their order, and open or closed iteration pacing.',
    defaultSectionId: 'runlogic',
    sectionIds: ['runlogic', 'pacing'],
    configPaths: [
      'run_logic.iterations',
      'run_logic.global_iterations',
      'run_logic.max_transactions',
      'run_logic.max_in_flight',
      'run_logic.workload_model',
      'run_logic.termination_mode',
      'run_logic.auto_transactions',
      'run_logic.block_scheduling',
      'run_logic.action_sequence',
      'run_logic.blocks',
      'pacing.type',
      'pacing.delay_ms',
      'pacing.min_delay_ms',
      'pacing.max_delay_ms',
      'pacing.interval_ms',
      'pacing.min_interval_ms',
      'pacing.max_interval_ms',
      'pacing.tps',
      'pacing.arrival_process',
      'pacing.burstiness',
      'pacing.seed',
      'pacing.rate_stages',
      'pacing.quota',
      'pacing.quota.tpm',
      'pacing.quota.rpm',
      'pacing.quota.estimated_tokens_per_request',
      'pacing.quota.burst_tokens',
      'pacing.quota.adaptive_aimd',
      'pacing.quota.default_tokens',
      'pacing.quota.headroom_ratio',
    ],
    modes: ALL_EDITOR_MODES,
  },
  {
    id: 'think_time',
    label: runtimeConfigGroupLabel('think_time'),
    description:
      'Pause behavior between VUsers actions across fixed, random, Gaussian (normal), uniform, and exponential distributions.',
    defaultSectionId: 'think',
    sectionIds: ['think'],
    configPaths: [
      'think_time.type',
      'think_time.mean_ms',
      'think_time.std_ms',
      'think_time.min_ms',
      'think_time.max_ms',
      'think_time.min_percent',
      'think_time.max_percent',
      'think_time.multiplier',
      'think_time.limit_ms',
      'think_time.ignore',
      'think_time.force',
      'think_time.distribution',
    ],
    modes: ALL_EDITOR_MODES,
  },
  {
    id: 'transport_connections',
    label: runtimeConfigGroupLabel('transport_connections'),
    description:
      'HTTP version, QUIC transport, IP family, connection pooling, redirects, DNS cache, receive buffer, timeouts and challenge delay, and native protocol transport.',
    defaultSectionId: 'http',
    defaultHttpTransportTab: 'connection',
    sectionIds: [
      'http',
      'jms',
      'kafka',
      'eventhubs',
      'websocket',
      'grpc',
      'database',
      'network',
      'appium',
      'java_http',
      'java_vuser',
    ],
    httpTransportTabs: ['connection', 'timeouts'],
    configPaths: [
      'http.version',
      'http.quic',
      'http.quic.handshake_timeout_ms',
      'http.quic.max_idle_timeout_ms',
      'http.quic.keep_alive_ms',
      'http.quic.alt_svc_cache',
      'http.quic.broken_ttl_ms',
      'http.ip_version',
      'http.connect_timeout_ms',
      'http.request_timeout_ms',
      'http.tls_timeout_ms',
      'http.idle_timeout_ms',
      'http.page_timeout_ms',
      'http.challenge_delay_ms',
      'http.max_conns_per_host',
      'http.max_idle_conns',
      'http.max_redirects',
      'http.keep_alive',
      'http.dns_cache',
      'http.receive_buffer_bytes',
    ],
    modes: ALL_EDITOR_MODES,
  },
  {
    id: 'security_proxy_auth',
    label: runtimeConfigGroupLabel('security_proxy_auth'),
    description:
      'TLS versions and certificates, single canonical HTTP proxy policy, HTTP authentication (including digest and NTLM), and SOAP WS-Security.',
    defaultSectionId: 'http',
    defaultHttpTransportTab: 'tls',
    // A native protocol's section also holds its security settings (Kafka
    // SASL, JMS TLS); the pill shows only when the catalog places some there.
    sectionIds: ['http', 'soap', 'jms', 'kafka', 'eventhubs', 'websocket', 'grpc', 'database', 'network', 'appium', 'java_vuser'],
    httpTransportTabs: ['tls', 'proxy', 'authentication'],
    configPaths: [
      'http.tls',
      'http.tls.insecure_skip_verify',
      'http.tls.min_version',
      'http.tls.max_version',
      'http.tls.ca_cert_file',
      'http.tls.client_cert_file',
      'http.tls.client_key_file',
      'http.proxy_mode',
      'http.proxy',
      'http.proxy.url',
      'http.proxy.pac_url',
      'http.proxy.username',
      'http.proxy.password',
      'http.proxy.no_proxy',
      'http.auth',
      'http.auth.type',
      'http.auth.username',
      'http.auth.password',
      'http.auth.token',
      'http.auth.domain',
      'http.auth.hosts',
      'soap.ws_security',
      'soap.ws_security.username_token',
      'soap.ws_security.username_token.username',
      'soap.ws_security.username_token.password',
      'soap.ws_security.username_token.password_type',
      'soap.ws_security.username_token.nonce',
      'soap.ws_security.username_token.created',
      'soap.ws_security.timestamp',
      'soap.ws_security.timestamp.ttl_seconds',
    ],
    modes: ALL_EDITOR_MODES,
  },
  {
    id: 'protocol_behavior_session',
    label: runtimeConfigGroupLabel('protocol_behavior_session'),
    description:
      'Request defaults (user agent, language, trace context), cookie, cache and HTML policies, HTTP outcome policies, SOAP envelope and faults, browser emulation, and Web HTTP/HTML compatibility.',
    defaultSectionId: 'http',
    defaultHttpTransportTab: 'request_defaults',
    sectionIds: ['http', 'soap', 'browser_emulation', 'web_runtime', 'jms', 'kafka', 'eventhubs', 'websocket', 'grpc', 'database', 'network', 'appium', 'java_vuser'],
    httpTransportTabs: ['request_defaults', 'session_cache', 'browser'],
    configPaths: [
      'http.user_agent',
      'http.accept_encoding',
      'http.accept_language',
      'http.traceparent',
      'http.traceparent_sampled',
      'http.max_meta_refresh',
      'http.default_headers',
      'http.default_header_list',
      'http.cookies_enabled',
      'http.clear_cookies_per_iteration',
      'http.cache_enabled',
      'http.cache_max_unused_iterations',
      'http.cache_excluded_mime_types',
      'http.html_parse_mode',
      'http.html_excluded_mime_types',
      'http.legacy_html_checks',
      'http.aura_recorded_failures',
      'http.http_errors_as_warnings',
      'http.fail_noncritical_resources',
      'http.resource_timeout_as_warning',
      'http.content_check_error_limit',
      'soap.version',
      'soap.namespaces',
      'soap.fault_handling',
      'soap.fault_handling.fail_on_fault',
      'browser_emulation',
      'web_runtime.additional_attributes',
      'web_runtime.download_filters',
      'web_runtime.content_checks',
      'web_runtime.network_simulation',
      'web_runtime.source_ips',
      'web_runtime.network_profiles',
      'web_runtime.streaming',
      'web_runtime.data_formatting',
    ],
    modes: ALL_EDITOR_MODES,
  },
  {
    id: 'errors_logging_diagnostics',
    label: runtimeConfigGroupLabel('errors_logging_diagnostics'),
    description:
      'Tri-state continue-on-error policy, retry rules, Retry-After handling, runtime log verbosity, evidence redaction, result diagnostics, and observability.',
    defaultSectionId: 'errors',
    sectionIds: ['errors', 'log'],
    configPaths: [
      'error_handling.continue_on_error',
      'error_handling.max_retries',
      'error_handling.retry_backoff',
      'error_handling.retry_delay_ms',
      'error_handling.retry_on',
      'error_handling.honor_retry_after',
      'error_handling.retry_after_max_ms',
      'error_handling.snapshot_on_error',
      'error_handling.fail_transaction_on_error_message',
      'log.level',
      'log.on_error_only',
      'log.extended_options',
      'log.error_buffer_bytes',
      'log.max_response_bytes',
      'log.redact_run_evidence',
      'results.message_detail',
      'results.property_analytics',
      'results.csv_exports',
      'results.protocol_mix',
      'results.protocol_mix.max_fallback_ratio',
      'results.protocol_mix.max_quic_failure_ratio',
      'results.protocol_mix.min_samples',
      'observability.external_metrics',
      'observability.trace_carrier',
    ],
    modes: ALL_EDITOR_MODES,
  },
]

export function normalizeRuntimeProtocol(protocol?: string): string {
  return (protocol || 'http').trim().toLowerCase() || 'http'
}

const HTTP_PROTOCOL_ALIASES: readonly string[] = ['http/1.1', 'http/2', 'http/3', 'https']

/**
 * Config subtrees a mode's editor has no control for. Search never offers
 * them there, so a pill never points at a panel without the setting (the
 * Author view shows the browser observer session only as a read-only summary
 * and has no HAR directory control; those are set in the script source or a
 * scenario override).
 */
const PATHS_WITHOUT_PANEL: Partial<Record<RuntimeSettingsEditorMode, readonly string[]>> = {
  author: [
    'browser.session',
    'browser.har_artifact_dir',
    // Imported JMeter and sampler schedule metadata is preserved for scenario
    // conversion and shown only as a read-only notice when present.
    'jmeter',
    'sampler_schedules',
    // Imported run order (block scheduling, lifecycle section sequence) is
    // preserved metadata the Author view shows only as a notice when the
    // script carries it; the run blocks' own modes set execution order.
    'run_logic.block_scheduling',
    'run_logic.action_sequence',
    // The script-level value has no effect (only an action's think time reads
    // it); a stored one shows a notice with a clear action.
    'think_time.force',
    // The script protocol (jms-solace, jms-ibmmq, ...) names the JMS provider.
    'jms.provider',
  ],
}

/** Normalizes a script protocol to the protocol names the catalog rows list (HTTP aliases are http). */
function catalogProtocolName(protocol?: string): string {
  const normalized = normalizeRuntimeProtocol(protocol)
  return HTTP_PROTOCOL_ALIASES.includes(normalized) ? 'http' : normalized
}

/**
 * Whether the catalog row for a config path (with or without the config.
 * prefix) applies to a script protocol. A path the catalog does not list
 * applies everywhere.
 */
export function runtimeCatalogPathAppliesToProtocol(path: string, protocol?: string): boolean {
  const bare = path.trim().replace(/^config\./, '')
  const field = RUNTIME_CONFIG_FIELDS.find(candidate => candidate.path === `config.${bare}`)
  if (!field) return true
  return field.protocols.includes('*') || field.protocols.includes(catalogProtocolName(protocol))
}

// Catalog scopes by bare path (no config. prefix): the modes each field is offered in.
const CATALOG_SCOPES_BY_PATH: ReadonlyMap<string, readonly string[]> = new Map(
  RUNTIME_CONFIG_FIELDS.map(field => [field.path.replace(/^config\./, ''), field.scopes]),
)

/**
 * Whether the catalog offers a config path (with or without the config.
 * prefix) in a mode, decided per field from its catalog scopes: the path's own
 * row decides; a struct path is offered when any field under it is; a key
 * under a map (http.default_headers.NAME) follows its map; a path the catalog
 * does not list (script metadata) is offered everywhere. think_time.force,
 * for one, is an import and Author setting only.
 */
export function runtimePathInMode(path: string, mode: RuntimeSettingsEditorMode): boolean {
  const bare = path.trim().replace(/^config\./, '')
  const own = CATALOG_SCOPES_BY_PATH.get(bare)
  if (own) return own.includes(mode)
  let descendants = false
  for (const [candidate, scopes] of CATALOG_SCOPES_BY_PATH) {
    if (!candidate.startsWith(`${bare}.`)) continue
    if (scopes.includes(mode)) return true
    descendants = true
  }
  if (descendants) return false
  const segments = bare.split('.')
  for (let length = segments.length - 1; length >= 1; length--) {
    const ancestor = CATALOG_SCOPES_BY_PATH.get(segments.slice(0, length).join('.'))
    if (ancestor) return ancestor.includes(mode)
  }
  return true
}

/** Whether a mode's editor renders a control for a config path (with or without the config. prefix). */
export function runtimePathHasPanel(path: string, mode?: RuntimeSettingsEditorMode): boolean {
  if (!mode) return true
  if (!runtimePathInMode(path, mode)) return false
  const excluded = PATHS_WITHOUT_PANEL[mode]
  if (!excluded) return true
  const bare = path.replace(/^config\./, '')
  return !excluded.some(prefix => bare === prefix || bare.startsWith(`${prefix}.`))
}

/**
 * The generated catalog rows (pkg/dsl/config_catalog.go) a protocol's editor
 * offers in a mode: universal rows plus the protocol's own, as
 * GET /api/v1/dsl/config-catalog serves them.
 */
export function catalogFieldsForProtocol(
  protocol: string | undefined,
  mode: RuntimeSettingsEditorMode,
): readonly CanonicalCatalogFieldRef[] {
  const catalogProtocol = catalogProtocolName(protocol)
  // A clear-only setting (validation rejects any value) has no entry control
  // in Author: a stored value shows with a remove action, so search does not
  // offer it as a setting to edit.
  return RUNTIME_CONFIG_FIELDS.filter(field =>
    field.scopes.includes(mode) && (field.protocols.includes('*') || field.protocols.includes(catalogProtocol))
    && !(mode === 'author' && field.clear_only)
    && runtimePathHasPanel(field.path, mode))
}

/**
 * The catalog rows a script's settings view offers in search: those of
 * catalogFieldsForProtocol, less the WebSocket settings of a script that
 * shows no WebSocket section (an HTTP script without WebSocket steps).
 */
export function catalogFieldsForScript(
  protocol: string | undefined,
  mode: RuntimeSettingsEditorMode,
  context: { webSocketSteps?: boolean } = {},
): readonly CanonicalCatalogFieldRef[] {
  const fields = catalogFieldsForProtocol(protocol, mode)
  if (normalizeRuntimeProtocol(protocol) === 'websocket' || context.webSocketSteps) return fields
  return fields.filter(field => !field.path.startsWith('config.websocket.'))
}

export function isHttpLikeRuntimeProtocol(protocol?: string): boolean {
  return HTTP_LIKE_PROTOCOLS.includes(normalizeRuntimeProtocol(protocol))
}

export function getCanonicalRuntimeGroup(
  groupId: CanonicalRuntimeGroupId,
): CanonicalRuntimeGroupDefinition {
  const found = CANONICAL_RUNTIME_GROUPS.find(group => group.id === groupId)
  return found ?? CANONICAL_RUNTIME_GROUPS[0]
}

export function isCanonicalGroupSupportedForProtocol(
  groupId: CanonicalRuntimeGroupId,
  protocol?: string,
  mode: RuntimeSettingsEditorMode = 'author',
): boolean {
  const group = getCanonicalRuntimeGroup(groupId)
  if (!group.modes.includes(mode)) {
    return false
  }
  const normalized = normalizeRuntimeProtocol(protocol)
  if (isHttpLikeRuntimeProtocol(normalized)) {
    return true
  }
  if (groupId === 'security_proxy_auth' || groupId === 'protocol_behavior_session') {
    // A native protocol's own section holds its security and session settings
    // (Kafka SASL, database DSN); the pill shows when the catalog places some
    // of the protocol's settings in this group, and opens that section.
    // The debugger has no session overrides for those sections, so it keeps
    // the pills hidden rather than opening an empty panel.
    return mode !== 'debug'
      && getNativeTransportSectionForProtocol(normalized) !== null
      && RUNTIME_CONFIG_FIELDS.some(field => field.group === groupId && field.scopes.includes(mode) && field.protocols.includes(normalized))
  }
  if (groupId === 'transport_connections') {
    // A protocol without its own runtime transport section has nowhere for
    // this pill to land, so the rail hides it.
    return getNativeTransportSectionForProtocol(normalized) !== null
  }
  return true
}

export function getCanonicalRuntimeGroupsForProtocol(
  protocol?: string,
  mode: RuntimeSettingsEditorMode = 'author',
): CanonicalRuntimeGroupDefinition[] {
  return CANONICAL_RUNTIME_GROUPS.filter(group =>
    isCanonicalGroupSupportedForProtocol(group.id, protocol, mode),
  )
}

export function getCanonicalGroupForSection(
  section: RuntimeSettingsSectionId,
  httpTransportTab?: HTTPTransportTabId,
): CanonicalRuntimeGroupId {
  switch (section) {
    case 'script_config':
    case 'imported_source':
      return 'target_identity'
    case 'runlogic':
    case 'pacing':
      return 'run_logic_pacing'
    case 'think':
      return 'think_time'
    case 'errors':
    case 'log':
      return 'errors_logging_diagnostics'
    // The SOAP section holds the envelope, namespaces and faults (protocol
    // behavior) and WS-Security (security). Arriving from the Security pill
    // keeps that pill active (see isLocationInCanonicalGroup).
    case 'browser_emulation':
    case 'web_runtime':
    case 'soap':
      return 'protocol_behavior_session'
    case 'jms':
    case 'kafka':
    case 'eventhubs':
    case 'websocket':
    case 'grpc':
    case 'database':
    case 'network':
    case 'appium':
      return 'transport_connections'
    // Java over HTTP and Java VUser settings are mostly protocol behavior (the
    // codec, JVM and class loading); Java VUser runner timeouts and JVM sharing
    // are its Transport sub-group.
    case 'java_http':
    case 'java_vuser':
      return 'protocol_behavior_session'
    case 'http':
      switch (httpTransportTab) {
        case 'tls':
        case 'proxy':
        case 'authentication':
          return 'security_proxy_auth'
        case 'request_defaults':
        case 'session_cache':
        case 'browser':
          return 'protocol_behavior_session'
        case 'connection':
        case 'timeouts':
        default:
          return 'transport_connections'
      }
    default:
      return 'target_identity'
  }
}

/**
 * The runtime section that edits a non-HTTP protocol's own transport, or null
 * when the protocol has none. Mirrors getRuntimeProtocolCapabilities (JMS
 * protocols are hyphenated: jms-solace, jms-ibmmq, jms-servicebus); the
 * parity test checks every SCRIPT_PROTOCOL_OPTIONS value.
 */
export function getNativeTransportSectionForProtocol(
  protocol?: string,
): RuntimeSettingsSectionId | null {
  const normalized = normalizeRuntimeProtocol(protocol)
  if (normalized.startsWith('jms')) return 'jms'
  switch (normalized) {
    case 'kafka':
      return 'kafka'
    case 'eventhubs':
      return 'eventhubs'
    case 'websocket':
      return 'websocket'
    case 'grpc':
      return 'grpc'
    case 'database':
      return 'database'
    case 'network':
      return 'network'
    case 'appium':
      return 'appium'
    case 'java_http':
      return 'java_http'
    case 'java_vuser':
      return 'java_vuser'
    default:
      return null
  }
}

export function getCanonicalGroupDestination(
  groupId: CanonicalRuntimeGroupId,
  protocol?: string,
): { section: RuntimeSettingsSectionId; httpTransportTab?: HTTPTransportTabId } {
  const normalized = normalizeRuntimeProtocol(protocol)
  // A browser script's transport, security and session settings are its
  // Playwright tab's (the HTTP transport panels are not offered to it).
  if (normalized === 'browser' && (groupId === 'transport_connections' || groupId === 'security_proxy_auth' || groupId === 'protocol_behavior_session')) {
    return { section: 'http', httpTransportTab: 'browser' }
  }
  switch (groupId) {
    case 'target_identity':
      // JMS scripts edit their broker target in the JMS section.
      return getNativeTransportSectionForProtocol(normalized) === 'jms' ? { section: 'jms' } : { section: 'script_config' }
    case 'run_logic_pacing':
      return { section: 'runlogic' }
    case 'think_time':
      return { section: 'think' }
    case 'transport_connections': {
      if (isHttpLikeRuntimeProtocol(normalized)) {
        return { section: 'http', httpTransportTab: 'connection' }
      }
      const nativeSection = getNativeTransportSectionForProtocol(normalized)
      return nativeSection ? { section: nativeSection } : { section: 'script_config' }
    }
    case 'security_proxy_auth': {
      // WS-Security exists only in the SOAP section; HTTP TLS, proxy and auth
      // stay one tab away in the HTTP section.
      if (normalized === 'soap') {
        return { section: 'soap' }
      }
      const nativeSection = isHttpLikeRuntimeProtocol(normalized) ? null : getNativeTransportSectionForProtocol(normalized)
      return nativeSection ? { section: nativeSection } : { section: 'http', httpTransportTab: 'tls' }
    }
    case 'protocol_behavior_session': {
      const nativeSection = isHttpLikeRuntimeProtocol(normalized) ? null : getNativeTransportSectionForProtocol(normalized)
      return nativeSection ? { section: nativeSection } : { section: 'http', httpTransportTab: 'request_defaults' }
    }
    case 'errors_logging_diagnostics':
      return { section: 'errors' }
  }
}

/**
 * Whether a section (and HTTP transport tab) belongs to a canonical group.
 * A section shared by several groups (soap) belongs to each of them.
 */
export function isLocationInCanonicalGroup(
  groupId: CanonicalRuntimeGroupId,
  section: RuntimeSettingsSectionId,
  httpTransportTab?: HTTPTransportTabId,
): boolean {
  const group = getCanonicalRuntimeGroup(groupId)
  if (!group.sectionIds.includes(section)) {
    return false
  }
  if (section !== 'http') {
    return true
  }
  // The Playwright tab lays its fields out in the groups it holds.
  if (httpTransportTab === 'browser') {
    return BROWSER_TAB_SUB_GROUPS.includes(groupId)
  }
  return getCanonicalGroupForSection('http', httpTransportTab) === groupId
}

const CANONICAL_GROUP_ID_SET: ReadonlySet<string> = new Set(CANONICAL_RUNTIME_GROUP_IDS)

function isCanonicalRuntimeGroupId(value: string): value is CanonicalRuntimeGroupId {
  return CANONICAL_GROUP_ID_SET.has(value)
}

function normalizeConfigPath(path: string): string {
  return path.trim().replace(/^config\./, '')
}

/** Longest entry equal to the path or a dot-separated ancestor of it. */
function longestSegmentPrefix<T>(
  path: string,
  entries: Iterable<[string, T]>,
): T | null {
  let best: { length: number; value: T } | null = null
  for (const [prefix, value] of entries) {
    if ((path === prefix || path.startsWith(`${prefix}.`)) && (!best || prefix.length > best.length)) {
      best = { length: prefix.length, value }
    }
  }
  return best ? best.value : null
}

const OFFLINE_CONFIG_PATH_ENTRIES: ReadonlyArray<[string, CanonicalRuntimeGroupId]> = CANONICAL_RUNTIME_GROUPS.flatMap(group =>
  group.configPaths.map(path => [path, group.id] as [string, CanonicalRuntimeGroupId]),
)

/**
 * Resolve the canonical group for a config path. Backend catalog fields win
 * when given; otherwise the offline configPaths decide. Matching is by whole
 * dot segments, so http.tls never captures http.tls_timeout_ms. Returns null
 * for paths the offline taxonomy does not cover (native protocol, config.browser
 * and Bruno blocks belong to the catalog) rather than guessing a group.
 */
export function getCanonicalGroupForPath(
  path: string,
  catalogFields?: readonly CanonicalCatalogFieldRef[],
): CanonicalRuntimeGroupId | null {
  const normalized = normalizeConfigPath(path)
  if (catalogFields && catalogFields.length > 0) {
    const fromCatalog = longestSegmentPrefix(
      normalized,
      catalogFields
        .filter(field => isCanonicalRuntimeGroupId(field.group))
        .map(field => [normalizeConfigPath(field.path), field.group as CanonicalRuntimeGroupId] as [string, CanonicalRuntimeGroupId]),
    )
    if (fromCatalog) {
      return fromCatalog
    }
  }
  return longestSegmentPrefix(normalized, OFFLINE_CONFIG_PATH_ENTRIES)
}

/** The runtime section (and HTTP transport tab) whose panel renders a setting. */
export interface RuntimeFieldLocation {
  section: RuntimeSettingsSectionId
  httpTransportTab?: HTTPTransportTabId
}

/**
 * Where ScriptRuntimeSettingsView renders each config path, matched by whole
 * dot segments (longest prefix wins). A panel belongs to one canonical group
 * and holds only that group's catalog fields, except the panels listed in
 * SHARED_RUNTIME_PANELS, which lay their fields out by group (the parity
 * tests check both). Search hits and override badges
 * route through this map so a pill opens the panel that holds the matched
 * field. A path with no panel falls back to the group default. The paths in
 * PROTOCOL_GATED_LOCATION_ROOTS have a panel only for the protocols their
 * catalog rows list (the messaging trace carrier, HTTP/3 protocol mix).
 */
const RUNTIME_FIELD_LOCATIONS: ReadonlyArray<[string, RuntimeFieldLocation]> = [
  ['base_url', { section: 'script_config' }],
  ['script', { section: 'script_config' }],
  ['native_services', { section: 'script_config' }],
  ['jmeter', { section: 'script_config' }],
  ['sampler_schedules', { section: 'script_config' }],
  ['run_logic', { section: 'runlogic' }],
  ['pacing', { section: 'pacing' }],
  ['think_time', { section: 'think' }],
  ['error_handling', { section: 'errors' }],
  ['results.message_detail', { section: 'errors' }],
  ['results.property_analytics', { section: 'errors' }],
  ['results.protocol_mix', { section: 'errors' }],
  ['results.csv_exports', { section: 'errors' }],
  ['observability', { section: 'errors' }],
  ['log', { section: 'log' }],
  ['soap', { section: 'soap' }],
  ['browser_emulation', { section: 'browser_emulation' }],
  ['web_runtime', { section: 'web_runtime' }],
  ['kafka', { section: 'kafka' }],
  ['jms', { section: 'jms' }],
  ['eventhubs', { section: 'eventhubs' }],
  ['websocket', { section: 'websocket' }],
  ['grpc', { section: 'grpc' }],
  ['database', { section: 'database' }],
  ['network', { section: 'network' }],
  // A database script's driver and a network script's target render on Script
  // configuration beside the base URL, not in their protocol sections.
  ['database.driver', { section: 'script_config' }],
  ['network.subprotocol', { section: 'script_config' }],
  ['network.host', { section: 'script_config' }],
  ['network.port', { section: 'script_config' }],
  ['appium', { section: 'appium' }],
  ['java_http', { section: 'java_http' }],
  ['java_vuser', { section: 'java_vuser' }],
  ['browser', { section: 'http', httpTransportTab: 'browser' }],
  // HTTP transport tabs (HttpRequestDefaultsEditor, HTTPReplayPolicyFields).
  ['http.user_agent', { section: 'http', httpTransportTab: 'request_defaults' }],
  ['http.accept_encoding', { section: 'http', httpTransportTab: 'request_defaults' }],
  ['http.accept_language', { section: 'http', httpTransportTab: 'request_defaults' }],
  ['http.traceparent', { section: 'http', httpTransportTab: 'request_defaults' }],
  ['http.traceparent_sampled', { section: 'http', httpTransportTab: 'request_defaults' }],
  ['http.default_headers', { section: 'http', httpTransportTab: 'request_defaults' }],
  ['http.default_header_list', { section: 'http', httpTransportTab: 'request_defaults' }],
  ['http.cookies_enabled', { section: 'http', httpTransportTab: 'session_cache' }],
  ['http.clear_cookies_per_iteration', { section: 'http', httpTransportTab: 'session_cache' }],
  ['http.cache_enabled', { section: 'http', httpTransportTab: 'session_cache' }],
  ['http.cache_max_unused_iterations', { section: 'http', httpTransportTab: 'session_cache' }],
  ['http.cache_excluded_mime_types', { section: 'http', httpTransportTab: 'session_cache' }],
  ['http.html_parse_mode', { section: 'http', httpTransportTab: 'session_cache' }],
  ['http.html_excluded_mime_types', { section: 'http', httpTransportTab: 'session_cache' }],
  ['http.legacy_html_checks', { section: 'http', httpTransportTab: 'session_cache' }],
  ['http.aura_recorded_failures', { section: 'http', httpTransportTab: 'session_cache' }],
  ['http.max_meta_refresh', { section: 'http', httpTransportTab: 'session_cache' }],
  ['http.http_errors_as_warnings', { section: 'http', httpTransportTab: 'session_cache' }],
  ['http.fail_noncritical_resources', { section: 'http', httpTransportTab: 'session_cache' }],
  ['http.resource_timeout_as_warning', { section: 'http', httpTransportTab: 'session_cache' }],
  ['http.content_check_error_limit', { section: 'http', httpTransportTab: 'session_cache' }],
  ['http.version', { section: 'http', httpTransportTab: 'connection' }],
  ['http.quic', { section: 'http', httpTransportTab: 'connection' }],
  ['http.ip_version', { section: 'http', httpTransportTab: 'connection' }],
  ['http.max_conns_per_host', { section: 'http', httpTransportTab: 'connection' }],
  ['http.max_idle_conns', { section: 'http', httpTransportTab: 'connection' }],
  ['http.max_redirects', { section: 'http', httpTransportTab: 'connection' }],
  ['http.dns_cache', { section: 'http', httpTransportTab: 'connection' }],
  ['http.receive_buffer_bytes', { section: 'http', httpTransportTab: 'connection' }],
  ['http.keep_alive', { section: 'http', httpTransportTab: 'connection' }],
  ['http.connect_timeout_ms', { section: 'http', httpTransportTab: 'timeouts' }],
  ['http.request_timeout_ms', { section: 'http', httpTransportTab: 'timeouts' }],
  ['http.tls_timeout_ms', { section: 'http', httpTransportTab: 'timeouts' }],
  ['http.idle_timeout_ms', { section: 'http', httpTransportTab: 'timeouts' }],
  ['http.page_timeout_ms', { section: 'http', httpTransportTab: 'timeouts' }],
  ['http.challenge_delay_ms', { section: 'http', httpTransportTab: 'timeouts' }],
  ['http.tls', { section: 'http', httpTransportTab: 'tls' }],
  ['http.proxy_mode', { section: 'http', httpTransportTab: 'proxy' }],
  ['http.proxy', { section: 'http', httpTransportTab: 'proxy' }],
  ['http.auth', { section: 'http', httpTransportTab: 'authentication' }],
]

/** Located paths whose panel shows them only for the protocols their catalog rows list. */
const PROTOCOL_GATED_LOCATION_ROOTS: readonly string[] = ['results.protocol_mix', 'observability.trace_carrier']

/**
 * Panels shared by several canonical groups: a protocol's own section holds
 * its target, transport, security and session settings, and lays them out in
 * data-canonical-group sub-groups (Kafka, Database, Network, Appium,
 * WebSocket); the SOAP section heads its envelope and WS-Security parts; the
 * Browser tab groups the Playwright identity, access and diagnostics. Every
 * other panel belongs to exactly one group and holds only that group's
 * catalog fields.
 */
export const SHARED_RUNTIME_PANELS: readonly RuntimeFieldLocation[] = [
  { section: 'soap' },
  { section: 'jms' },
  { section: 'kafka' },
  { section: 'eventhubs' },
  { section: 'websocket' },
  { section: 'grpc' },
  { section: 'database' },
  { section: 'network' },
  { section: 'appium' },
  { section: 'java_http' },
  { section: 'java_vuser' },
  { section: 'http', httpTransportTab: 'browser' },
]

export function isSharedRuntimePanel(location: RuntimeFieldLocation): boolean {
  return SHARED_RUNTIME_PANELS.some(panel => sameRuntimeFieldLocation(panel, location))
}

function isRuntimeFieldLocationAvailable(location: RuntimeFieldLocation, protocol: string, context: RuntimeProtocolContext): boolean {
  if (!runtimeSettingsSectionIsAvailable(location.section, protocol, context)) {
    return false
  }
  return !location.httpTransportTab || httpTransportTabIsAvailable(location.httpTransportTab, protocol)
}

/**
 * The panel that renders a config path for this protocol, or null when the
 * path has no panel or its section is hidden for the protocol (browser
 * emulation on a browser script, for example). The context says what the
 * script runs beyond its protocol: an HTTP script with ws_* steps has the
 * WebSocket section.
 */
export function getRuntimeFieldLocation(
  path: string,
  protocol?: string,
  context: RuntimeProtocolContext = {},
): RuntimeFieldLocation | null {
  const normalized = normalizeRuntimeProtocol(protocol)
  // The shared HTTP rows a browser script honors (HTTP errors as warnings, the
  // new-user cache pair) render on its Playwright tab.
  if (normalized === 'browser' && isBrowserSharedRuntimePath(path)) {
    return { section: 'http', httpTransportTab: 'browser' }
  }
  const bare = normalizeConfigPath(path)
  const location = longestSegmentPrefix(bare, RUNTIME_FIELD_LOCATIONS)
  if (!location || !isRuntimeFieldLocationAvailable(location, normalized, context)) {
    return null
  }
  const gatedRoot = PROTOCOL_GATED_LOCATION_ROOTS.find(root => bare === root || bare.startsWith(`${root}.`))
  if (gatedRoot && !runtimeCatalogPathAppliesToProtocol(bare === gatedRoot ? firstCatalogPathUnder(gatedRoot) : bare, normalized)) {
    return null
  }
  return location
}

/** The first catalog row at or under a config path, for a struct path with no row of its own. */
function firstCatalogPathUnder(root: string): string {
  const own = RUNTIME_CONFIG_FIELDS.find(field => field.path === `config.${root}` || field.path.startsWith(`config.${root}.`))
  return own ? own.path : root
}

function sameRuntimeFieldLocation(a: RuntimeFieldLocation, b: RuntimeFieldLocation): boolean {
  return a.section === b.section && (a.section !== 'http' || a.httpTransportTab === b.httpTransportTab)
}

/**
 * Where a pill opens when it stands for specific fields (search hits or
 * overridden paths). The group default wins when it already renders one of
 * the fields; otherwise the first field with a panel decides. With no fields,
 * or none with a panel, this is getCanonicalGroupDestination.
 */
export function getCanonicalGroupDestinationForPaths(
  groupId: CanonicalRuntimeGroupId,
  protocol: string | undefined,
  paths: readonly string[],
  context: RuntimeProtocolContext = {},
): RuntimeFieldLocation {
  const fallback = getCanonicalGroupDestination(groupId, protocol)
  const locations = paths
    .map(path => getRuntimeFieldLocation(path, protocol, context))
    .filter((location): location is RuntimeFieldLocation => location !== null)
  if (locations.length === 0 || locations.some(location => sameRuntimeFieldLocation(location, fallback))) {
    return fallback
  }
  return locations[0]
}

/**
 * Panels shared by several groups that lay their fields out in
 * data-canonical-group sub-groups (CanonicalSubGroup), with the groups they
 * hold. Inside a group the panel shows only that group's sub-groups, so a
 * protocol's TLS and SASL settings sit under Security, proxy & auth and its
 * timeouts under Transport & connections. A parity test checks these lists
 * against the catalog and the rendered sub-groups.
 */
export const RUNTIME_PANEL_SUB_GROUPS: Readonly<Partial<Record<RuntimeSettingsSectionId, readonly CanonicalRuntimeGroupId[]>>> = {
  soap: ['security_proxy_auth', 'protocol_behavior_session'],
  jms: ['target_identity', 'transport_connections', 'security_proxy_auth', 'protocol_behavior_session'],
  kafka: ['target_identity', 'transport_connections', 'security_proxy_auth', 'protocol_behavior_session'],
  eventhubs: ['target_identity', 'transport_connections', 'security_proxy_auth', 'protocol_behavior_session', 'errors_logging_diagnostics'],
  websocket: ['target_identity', 'transport_connections', 'protocol_behavior_session'],
  grpc: ['target_identity', 'transport_connections', 'security_proxy_auth', 'protocol_behavior_session'],
  database: ['transport_connections', 'security_proxy_auth', 'protocol_behavior_session'],
  network: ['target_identity', 'transport_connections', 'security_proxy_auth', 'protocol_behavior_session'],
  appium: ['target_identity', 'transport_connections', 'protocol_behavior_session'],
  java_http: ['protocol_behavior_session'],
  java_vuser: ['transport_connections', 'protocol_behavior_session'],
}

/**
 * The groups the Playwright browser tab (HTTP section, browser scripts) lays
 * its fields out in: identity and viewport under Target & identity, QUIC under
 * Transport, access and review policy under Security, runtime and cache under
 * Protocol behavior, screenshots, HAR and page evidence under Errors.
 */
export const BROWSER_TAB_SUB_GROUPS: readonly CanonicalRuntimeGroupId[] = [
  'target_identity',
  'transport_connections',
  'security_proxy_auth',
  'protocol_behavior_session',
  'errors_logging_diagnostics',
]

/** The groups a sub-grouped panel holds, or undefined for a panel of one group. */
export function runtimePanelSubGroups(panel: RuntimeFieldLocation): readonly CanonicalRuntimeGroupId[] | undefined {
  if (panel.section === 'http') return panel.httpTransportTab === 'browser' ? BROWSER_TAB_SUB_GROUPS : undefined
  return RUNTIME_PANEL_SUB_GROUPS[panel.section]
}

/**
 * Every Author panel in the order a group lists them. The HTTP transport
 * section contributes one panel per tab, so a group shows its own tabs as
 * sub-sections (Transport: connection and timeouts; Security: TLS, proxy and
 * authentication).
 */
export const RUNTIME_PANEL_ORDER: readonly RuntimeFieldLocation[] = [
  { section: 'script_config' },
  { section: 'imported_source' },
  { section: 'runlogic' },
  { section: 'pacing' },
  { section: 'think' },
  { section: 'http', httpTransportTab: 'request_defaults' },
  { section: 'http', httpTransportTab: 'session_cache' },
  { section: 'http', httpTransportTab: 'connection' },
  { section: 'http', httpTransportTab: 'timeouts' },
  { section: 'http', httpTransportTab: 'tls' },
  { section: 'http', httpTransportTab: 'proxy' },
  { section: 'http', httpTransportTab: 'authentication' },
  { section: 'http', httpTransportTab: 'browser' },
  { section: 'browser_emulation' },
  { section: 'web_runtime' },
  { section: 'soap' },
  { section: 'java_http' },
  { section: 'jms' },
  { section: 'kafka' },
  { section: 'eventhubs' },
  { section: 'websocket' },
  { section: 'grpc' },
  { section: 'database' },
  { section: 'network' },
  { section: 'appium' },
  { section: 'java_vuser' },
  { section: 'errors' },
  { section: 'log' },
]

/** Whether a panel holds settings of a canonical group (a sub-grouped panel holds each of its listed groups). */
export function isPanelInCanonicalGroup(groupId: CanonicalRuntimeGroupId, panel: RuntimeFieldLocation): boolean {
  const subGroups = runtimePanelSubGroups(panel)
  if (subGroups) return subGroups.includes(groupId)
  return getCanonicalGroupForSection(panel.section, panel.httpTransportTab) === groupId
}

/**
 * The Author panels a canonical group shows for a protocol, in display order:
 * the group's own panels and the sub-groups it holds in shared panels. Empty
 * when nothing in the group applies to the protocol (the view says so).
 */
export function getCanonicalGroupPanels(
  groupId: CanonicalRuntimeGroupId,
  protocol?: string,
  context: RuntimeProtocolContext = {},
): RuntimeFieldLocation[] {
  const normalized = normalizeRuntimeProtocol(protocol)
  return RUNTIME_PANEL_ORDER.filter(panel =>
    isRuntimeFieldLocationAvailable(panel, normalized, context) && isPanelInCanonicalGroup(groupId, panel))
}

/**
 * Panels that render some of a group's catalog fields but are shown in
 * another group (the Playwright browser tab of a browser script holds its
 * proxy, credentials and diagnostics under Protocol behavior & session). The
 * group points to each, so every setting of the group stays one click away.
 */
export function getCanonicalGroupPanelPointers(
  groupId: CanonicalRuntimeGroupId,
  protocol: string | undefined,
  mode: RuntimeSettingsEditorMode,
  context: RuntimeProtocolContext = {},
): RuntimeFieldLocation[] {
  const shown = getCanonicalGroupPanels(groupId, protocol, context)
  const pointers: RuntimeFieldLocation[] = []
  for (const field of catalogFieldsForProtocol(protocol, mode)) {
    if (field.group !== groupId) continue
    const location = getRuntimeFieldLocation(field.path, protocol, context)
    if (!location || shown.some(panel => sameRuntimeFieldLocation(panel, location)) || pointers.some(panel => sameRuntimeFieldLocation(panel, location))) continue
    pointers.push(location)
  }
  return pointers
}

/** Plan 6.2 names for the shared primitives. */
export const getCanonicalGroupsForProtocol = getCanonicalRuntimeGroupsForProtocol
export const mapLegacySectionToCanonicalGroup = getCanonicalGroupForSection

/**
 * True when TLS max version is below 1.3 while the script's effective HTTP
 * policy uses HTTP/3. An empty httpVersion inherits the protocol alias default
 * (script.protocol http/3 means HTTP/3, as dsl.InheritedHTTPVersion does), so
 * callers pass script.protocol to catch the unset-version case.
 */
export function isTlsMaxVersionIncompatibleWithHttp3(
  httpVersion?: string,
  tlsMaxVersion?: string,
  protocol?: string,
): boolean {
  const normalizedTlsMax = (tlsMaxVersion || '').trim()
  const effective = inheritedHTTPActionVersion(
    normalizeRuntimeProtocol(protocol),
    httpVersion === undefined || httpVersion.trim() === '' ? undefined : httpVersion,
  )
  if (effective !== '3' && effective !== 'auto+h3') {
    return false
  }
  return (
    normalizedTlsMax === '1.0' ||
    normalizedTlsMax === '1.1' ||
    normalizedTlsMax === '1.2'
  )
}

export function getTlsMaxVersionHttp3Warning(
  httpVersion?: string,
  tlsMaxVersion?: string,
  protocol?: string,
): string | null {
  if (!isTlsMaxVersionIncompatibleWithHttp3(httpVersion, tlsMaxVersion, protocol)) {
    return null
  }
  return `HTTP/3 (QUIC) requires TLS 1.3; setting TLS max version to ${tlsMaxVersion} (< 1.3) will prevent HTTP/3 handshakes.`
}

export function hasIgnoredSoapConfigOnHttpScript(
  protocol?: string,
  config?: ScriptConfig,
): boolean {
  if (!HTTP_SCRIPT_PROTOCOLS.includes(normalizeRuntimeProtocol(protocol))) {
    return false
  }
  const soap = config?.soap
  if (!soap) {
    return false
  }
  const hasNamespaces = Boolean(soap.namespaces && Object.keys(soap.namespaces).length > 0)
  const hasWsSecurity = Boolean(
    soap.ws_security &&
      (soap.ws_security.username_token || soap.ws_security.timestamp),
  )
  const hasFaultHandling = Boolean(
    soap.fault_handling && soap.fault_handling.fail_on_fault !== undefined,
  )
  return Boolean(soap.version || hasNamespaces || hasWsSecurity || hasFaultHandling)
}

export function hasReadOnlyScheduleCompatibility(config?: ScriptConfig): boolean {
  if (!config) {
    return false
  }
  const hasJmeter = Boolean(
    config.jmeter && Object.keys(config.jmeter).length > 0,
  )
  const hasSchedules = Boolean(
    config.sampler_schedules && config.sampler_schedules.length > 0,
  )
  return hasJmeter || hasSchedules
}
