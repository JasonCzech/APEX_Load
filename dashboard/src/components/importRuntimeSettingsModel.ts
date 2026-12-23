import {
 RUNTIME_CONFIG_FIELDS,
 RUNTIME_CONFIG_GROUPS,
 runtimeConfigField,
 runtimeConfigFieldDisplayLabel,
 runtimeConfigLabelWithUnit,
 type RuntimeConfigGroupId,
 type RuntimeConfigGroupLabel,
} from '../types/generated/runtimeConfigCatalog'
import { useEffect, useState } from 'react'
import { request } from '../hooks/apiClient'
import type { ScriptDefinition } from '../types/scripts'
import { getImportSummary } from './scriptEditorImportModel'
import { formatRuntimeDispositionReason, readImportedRuntimeFiles, readImportedRuntimeSettingDispositions } from './scriptEditorRuntimeSettingsModel'
import { draftRuntimeSettingNote, runtimeSettingEffects } from './importRuntimeSettingNotes'
import { protocolsAreAllSoap, soapInactiveNote } from './runtime-settings/soapInactiveSettings'
import { getCanonicalGroupForPath } from './runtime-settings/canonicalRuntimeTaxonomy'
import { canonicalPacingType } from './runtimeWorkspaceModel'
import { isExchangeCaptureApplicable, isWebSocketSettingsProtocol, scriptUsesWebSocketSteps } from './runtimeSettingsModel'
import { canonicalThinkTimeType } from './thinkTimeConfig'
import { RUN_EVIDENCE_REDACTION_EFFECT, RUN_EVIDENCE_REDACTION_LABEL } from './runEvidenceRedactionCopy'

// The canonical group labels and ids, generated from pkg/dsl/config_catalog.go.
export const IMPORT_RUNTIME_GROUP_LABELS: readonly RuntimeConfigGroupLabel[] = RUNTIME_CONFIG_GROUPS.map(group => group.label)

export type CanonicalRuntimeGroup = RuntimeConfigGroupLabel

export type CanonicalRuntimeGroupId = RuntimeConfigGroupId

export const IMPORT_RUNTIME_GROUP_ID_BY_LABEL = Object.fromEntries(
 RUNTIME_CONFIG_GROUPS.map(group => [group.label, group.id]),
) as Record<CanonicalRuntimeGroup, CanonicalRuntimeGroupId>

// Where a setting's draft value comes from: every row, rows edited in this
// review, rows with source evidence from the importer, and rows left at the
// engine default. Mapping status has its own checkboxes.
export const PROVENANCE_FILTERS = ['All settings', 'Modified', 'Imported', 'Default'] as const
export type ProvenanceFilterOption = (typeof PROVENANCE_FILTERS)[number]

export const LEGACY_CATEGORY_TO_CANONICAL_GROUP: Record<string, CanonicalRuntimeGroup> = {
 'Target & identity': 'Target & identity',
 target_identity: 'Target & identity',
 'Run logic & pacing': 'Run logic & pacing',
 run_logic_pacing: 'Run logic & pacing',
 'Run logic': 'Run logic & pacing',
 runlogic: 'Run logic & pacing',
 profileactions: 'Run logic & pacing',
 Pacing: 'Run logic & pacing',
 pacing: 'Run logic & pacing',
 'Think time': 'Think time',
 think_time: 'Think time',
 thinktime: 'Think time',
 'Transport & connections': 'Transport & connections',
 transport_connections: 'Transport & connections',
 HTTP: 'Transport & connections',
 web: 'Transport & connections',
 modemspeed: 'Protocol behavior & session',
 networkspeedsimulation: 'Protocol behavior & session',
 'Network speed simulation': 'Protocol behavior & session',
 'Security, proxy & auth': 'Security, proxy & auth',
 security_proxy_auth: 'Security, proxy & auth',
 Proxy: 'Security, proxy & auth',
 proxy: 'Security, proxy & auth',
 TLS: 'Security, proxy & auth',
 'Protocol behavior & session': 'Protocol behavior & session',
 protocol_behavior_session: 'Protocol behavior & session',
 'Browser emulation': 'Protocol behavior & session',
 browseremulation: 'Protocol behavior & session',
 'Web runtime': 'Protocol behavior & session',
 SOAP: 'Protocol behavior & session',
 Browser: 'Protocol behavior & session',
 WebSocket: 'Protocol behavior & session',
 Kafka: 'Protocol behavior & session',
 'Kafka producer (Java source)': 'Protocol behavior & session',
 JMS: 'Protocol behavior & session',
 Filters: 'Protocol behavior & session',
 filters: 'Protocol behavior & session',
 'Errors, logging & diagnostics': 'Errors, logging & diagnostics',
 errors_logging_diagnostics: 'Errors, logging & diagnostics',
 'Error handling': 'Errors, logging & diagnostics',
 Logging: 'Errors, logging & diagnostics',
 log: 'Errors, logging & diagnostics',
 Diagnostics: 'Errors, logging & diagnostics',
}

export type ImportRuntimeField = {
 category: string
 group: CanonicalRuntimeGroup
 groupId?: CanonicalRuntimeGroupId
 subgroup?: string
 path: string
 label: string
 type: string
 options?: string[]
 protocols?: string[]
 secret?: boolean
 triState?: boolean
 /** The import POST refuses a typed literal here; a new value must be a Credentials reference. */
 credentialReference?: boolean
 /**
  * Validation rejects any value here, so the editor shows a stored value
  * with a remove action and offers no entry (IMPORT_CLEAR_ONLY_PATHS).
  */
 clearOnly?: boolean
 /** Listed for review only; the setting is edited in Author after import (IMPORT_REVIEW_ONLY_PATHS). */
 readOnly?: boolean
}

export type RemoteImportRuntimeField = {
 category?: string
 group?: string
 group_id?: string
 subgroup?: string
 path: string
 label?: string
 type?: string
 unit?: string
 options?: string[]
 protocols?: string[]
 secret?: boolean
 /** How the override lifecycle seals a typed value; "always" means a new value must be a Credentials reference. */
 sealed?: 'always' | 'conditional'
 tri_state?: boolean
 clear_only?: boolean
}

export type RemoteImportRuntimeFieldsEnvelope = {
 groups?: Array<{ id: string; label: string }>
 fields?: RemoteImportRuntimeField[]
}

type Field = ImportRuntimeField

// Versioned HTTP spellings a script carries are HTTP-family scripts, as the
// catalog filter treats them (dsl.ProtocolFamily).
const VERSIONED_HTTP_PROTOCOLS = ['http/1.1', 'http/2', 'http/3']

// The HTTP family the catalog names (protoHTTPFamily), with the versioned HTTP
// spellings. A browser script is not one: it has its own browser settings.
export const HTTP_FAMILY_PROTOCOLS: readonly string[] = ['http', ...VERSIONED_HTTP_PROTOCOLS, 'soap', 'java_http']

/** WebSocket settings apply: a WebSocket script, or an HTTP script with ws_* steps. */
function webSocketSettingsApply(script: ScriptDefinition): boolean {
 const protocol = (script.protocol || '').trim().toLowerCase()
 if (protocol === 'websocket') return true
 return isWebSocketSettingsProtocol(protocol) && scriptUsesWebSocketSteps(script)
}

const ADDITIONAL_SETTING_EFFECTS: Record<string, string> = {
 'config.base_url': 'Sets the base target origin prepended to relative request URLs during replay.',
 'config.run_logic.workload_model': 'Selects how VUsers or arrival rates are scheduled across the run.',
 'config.run_logic.max_in_flight': 'Caps how many open-model iterations run at once when using arrival-rate scheduling; arrivals beyond it are shed.',
 'config.run_logic.auto_transactions': 'Wraps each top-level action in an automatic transaction for per-action SLA tracking.',
 'config.run_logic.termination_mode': 'Chooses whether the run duration or the iteration count stops execution.',
 'config.run_logic.block_scheduling': 'Preserved from the source script; it does not change execution order (run logic blocks set the order). On Java VUser scripts a value other than sequential turns off shared-JVM pooling.',
 'config.run_logic.action_sequence': 'Preserved from the source script; it does not change execution order. On Java VUser scripts a non-empty sequence turns off shared-JVM pooling.',
 'config.pacing.arrival_process': 'Selects the inter-arrival distribution used when pacing to a target TPS.',
 'config.pacing.burstiness': 'Sets the gamma shape parameter that controls how bursty gamma arrivals are.',
 'config.pacing.seed': 'Seeds random pacing and arrival sampling so runs repeat the same schedule.',
 'config.pacing.quota.tpm': 'Caps LLM token consumption per minute when pacing to a quota.',
 'config.pacing.quota.rpm': 'Caps requests per minute when pacing to a quota.',
 'config.pacing.quota.estimated_tokens_per_request': 'Reserves this many tokens per request before actual usage is observed.',
 'config.pacing.quota.burst_tokens': 'Sets the token bucket burst capacity for quota pacing.',
 'config.pacing.quota.adaptive_aimd': 'Backs off and probes the request rate when rate-limit responses arrive.',
 'config.pacing.quota.default_tokens': 'Counts this many tokens for a response that omits token usage.',
 'config.pacing.quota.headroom_ratio': 'Targets this fraction of the configured TPM or RPM quota.',
 // The runtime reads only an action's own think_time.force (pkg/dsl/config_catalog.go).
 'config.think_time.force': 'Has no effect at script level; only an action\'s own think time with force set waits its delay verbatim, regardless of ignore or scaling rules.',
 'config.http.auth.hosts': 'Limits default HTTP credentials to these hosts or host:port values.',
 'config.web_runtime.download_filters.mode': 'Allows or blocks embedded resource downloads by host.',
 'config.web_runtime.download_filters.hosts': 'Lists the host patterns the resource download filter matches.',
 'config.web_runtime.source_ips': 'Binds VUser connections to these local source IP addresses.',
 'config.error_handling.retry_on': 'Lists the failure classes eligible for retry, such as 429, 5xx, timeout, or network.',
 'config.results.protocol_mix.max_fallback_ratio': 'Fails the protocol mix check when more auto+h3 requests than this share fall back to TCP.',
 'config.results.protocol_mix.max_quic_failure_ratio': 'Fails the protocol mix check when more QUIC attempts than this share fail.',
 'config.results.protocol_mix.min_samples': 'Waits for this many eligible requests before evaluating protocol mix thresholds.',
 'config.think_time.distribution': 'Overrides the statistical distribution used to sample think-time delays between actions.',
 'config.http.quic.handshake_timeout_ms': 'Limits how long an HTTP/3 QUIC handshake may take before failing.',
 'config.http.quic.max_idle_timeout_ms': 'Controls how long an idle HTTP/3 QUIC connection stays open before closing.',
 'config.http.quic.keep_alive_ms': 'Sends periodic QUIC PING frames at this interval to keep HTTP/3 connections alive.',
 'config.http.quic.broken_ttl_ms': 'Sets how long a failed HTTP/3 endpoint cools down before retrying QUIC.',
 'config.http.quic.alt_svc_cache': 'Caches server Alt-Svc headers so subsequent requests can upgrade to HTTP/3.',
 'config.http.tls_timeout_ms': 'Limits how long the TLS handshake phase can take before timing out.',
 'config.http.max_idle_conns': 'Caps the total number of idle keep-alive connections retained across all hosts.',
 'config.http.tls.insecure_skip_verify': 'Skips server TLS certificate chain and hostname verification during handshakes.',
 'config.http.tls.client_cert_file': 'Presents this PEM client certificate during mutual TLS handshakes.',
 'config.http.tls.client_key_file': 'Uses this PEM private key for mutual TLS client authentication.',
 'config.http.tls.ca_cert_file': 'Trusts server certificates signed by this custom CA bundle.',
 'config.http.proxy.username': 'Authenticates to the outbound HTTP proxy with this username.',
 'config.http.proxy.password': 'Authenticates to the outbound HTTP proxy with this password. A new value must be a Credentials reference.',
 'config.http.auth.password': 'Supplies the default password for HTTP authentication challenges. A new value must be a Credentials reference.',
 'config.http.auth.token': 'Sends this bearer token for HTTP bearer authentication. A new value must be a Credentials reference.',
 'config.soap.ws_security.username_token.password': 'Injects this password into the SOAP WS-Security UsernameToken header. A new value must be a Credentials reference.',
 'config.http.proxy.no_proxy': 'Bypasses the configured proxy for matching hostnames, domains, or CIDRs.',
 'config.http.auth.type': 'Selects the default HTTP authentication scheme applied to challenged requests.',
 'config.http.auth.username': 'Supplies the default username for HTTP authentication challenges.',
 'config.http.auth.domain': 'Supplies the Windows or Active Directory domain for NTLM authentication.',
 'config.soap.ws_security.username_token.username': 'Injects this username into the SOAP WS-Security UsernameToken header.',
 'config.soap.ws_security.username_token.password_type': 'Selects cleartext or digest encoding for the WS-Security UsernameToken password.',
 'config.soap.ws_security.username_token.nonce': 'Adds a random base64 Nonce element to the WS-Security UsernameToken header.',
 'config.soap.ws_security.username_token.created': 'Adds a UTC wsu:Created timestamp element to the WS-Security UsernameToken header.',
 'config.soap.ws_security.timestamp.ttl_seconds': 'Sets the time-to-live in seconds for the SOAP wsu:Timestamp security header.',
 'config.soap.version': 'Selects the SOAP envelope namespace and content-type framing version.',
 'config.soap.fault_handling.fail_on_fault': 'Marks the SOAP action failed whenever the response body contains a SOAP Fault element.',
 'config.http.user_agent': 'Sends this default User-Agent header on HTTP requests. A specific or custom browser emulation mode replaces it during replay.',
 'config.http.accept_language': 'Sends a language preference that can change localized server responses. A browser emulation language replaces it during replay.',
 'config.http.traceparent': 'Injects a W3C traceparent header on outbound HTTP requests for distributed tracing.',
 'config.http.traceparent_sampled': 'Sets the sampled flag on generated W3C traceparent headers.',
 'config.http.cookies_enabled': 'Maintains a per-VUser HTTP cookie jar across requests.',
 'config.http.clear_cookies_per_iteration': 'Flushes the per-VUser cookie jar at the start of every iteration.',
 'config.http.cache_enabled': 'Simulates per-VUser HTTP response caching using ETag and Last-Modified headers. A set browser emulation "Simulate browser cache" value replaces it during replay.',
 'config.http.aura_recorded_failures': 'Controls whether recorded Salesforce Aura action failures fail, warn, or are ignored.',
 'config.browser_emulation.mode': 'Selects preset browser profile emulation, a custom User-Agent, or disables emulation.',
 'config.browser_emulation.cache.simulate_cache': 'Enables per-VUser HTTP response caching under browser emulation rules.',
 'config.browser_emulation.cache.cache_content_urls': 'Restricts simulated browser cache storage to HTML content responses.',
 'config.browser_emulation.cache.check_newer_versions': 'Revalidates cached responses with the origin server on every visit.',
 'config.browser_emulation.cache.download_non_html_resources': 'Parses HTML responses and automatically fetches embedded images, stylesheets, and scripts.',
 'config.browser_emulation.cache.new_user_each_iteration': 'Resets emulated browser session state and cookies at the start of each iteration.',
 'config.browser_emulation.cache.simulate_prefetch': 'Fetches HTML prefetch, preload, and prerender resource hints during replay.',
 'config.web_runtime.network_simulation.mode': 'Selects maximum throughput (no throttling), a preset profile, or custom network throttling parameters.',
 'config.web_runtime.network_simulation.preset': 'Applies a named network bandwidth and latency profile per VUser.',
 'config.web_runtime.network_simulation.bandwidth_kbps': 'Throttles combined upstream and downstream per-VUser bandwidth to this rate.',
 'config.web_runtime.network_simulation.latency_ms': 'Adds artificial network round-trip latency to every HTTP connection.',
 'config.web_runtime.network_simulation.jitter_ms': 'Adds randomized latency jitter in milliseconds to simulated network delays.',
 'config.web_runtime.network_simulation.packet_loss_pct': 'Simulates network packet loss at this percentage rate.',
 'config.web_runtime.streaming.mode': 'Selects how media streaming playback buffering and bitrate selection are emulated.',
 'config.web_runtime.streaming.buffer_size_seconds': 'Sets the target media playback buffer duration in seconds.',
 'config.web_runtime.streaming.fixed_bitrate_kbps': 'Pins simulated media streaming playback to this fixed bitrate in kilobits per second.',
 'config.web_runtime.streaming.bandwidth_estimation': 'Chooses the adaptive bitrate bandwidth estimation strategy for streaming actions.',
 'config.web_runtime.data_formatting.auto_detect': 'Automatically detects and applies data format extensions to request and response payloads.',
 'config.error_handling.snapshot_on_error': 'Captures request and response diagnostic snapshots whenever an action fails.',
 'config.error_handling.retry_backoff': 'Selects fixed, exponential, or Retry-After delay progression between action retries.',
 'config.error_handling.honor_retry_after': 'Honors HTTP 429 and 503 Retry-After response headers when scheduling retries.',
 'config.error_handling.retry_after_max_ms': 'Caps the maximum delay waited when honoring an HTTP Retry-After header.',
 'config.log.redact_run_evidence': RUN_EVIDENCE_REDACTION_EFFECT,
}

Object.assign(runtimeSettingEffects, ADDITIONAL_SETTING_EFFECTS)

export function resolveCanonicalRuntimeGroup(categoryOrGroup: string, path?: string): CanonicalRuntimeGroup {
 if ((IMPORT_RUNTIME_GROUP_LABELS as readonly string[]).includes(categoryOrGroup)) {
  return categoryOrGroup as CanonicalRuntimeGroup
 }
 if (categoryOrGroup in IMPORT_RUNTIME_GROUP_ID_BY_LABEL) {
  return categoryOrGroup as CanonicalRuntimeGroup
 }
 const byGroupId = Object.entries(IMPORT_RUNTIME_GROUP_ID_BY_LABEL).find(([, id]) => id === categoryOrGroup)?.[0] as CanonicalRuntimeGroup | undefined
 if (byGroupId) return byGroupId
 if (path) {
  const byPath = canonicalRuntimeGroupForPath(path)
  if (byPath) return byPath
 }
 const direct = LEGACY_CATEGORY_TO_CANONICAL_GROUP[categoryOrGroup]
 if (direct) return direct
 const normalized = categoryOrGroup.replace(/\s+/g, '').toLowerCase()
 if (normalized.startsWith('runlogic') || normalized === 'profileactions' || normalized === 'pacing') return 'Run logic & pacing'
 if (normalized.includes('thinktime')) return 'Think time'
 if (normalized.includes('proxy') || normalized.includes('tls') || normalized.includes('security') || normalized.includes('auth')) return 'Security, proxy & auth'
 if (normalized.includes('error') || normalized.includes('log') || normalized.includes('diagnostic')) return 'Errors, logging & diagnostics'
 if (normalized.includes('target') || normalized.includes('identity')) return 'Target & identity'
 if (normalized.includes('transport') || normalized === 'http' || normalized === 'web') return 'Transport & connections'
 return 'Protocol behavior & session'
}

// Subgroup buckets for resolveRuntimeSubgroup. The canonical group of a path
// comes from getCanonicalGroupForPath (runtime-settings/canonicalRuntimeTaxonomy),
// the one path resolver parity-tested against pkg/dsl/config_catalog.go.
const TRANSPORT_HTTP_PATHS = new Set([
 'config.http.version',
 'config.http.connect_timeout_ms',
 'config.http.request_timeout_ms',
 'config.http.tls_timeout_ms',
 'config.http.idle_timeout_ms',
 'config.http.page_timeout_ms',
 'config.http.max_conns_per_host',
 'config.http.max_idle_conns',
 'config.http.keep_alive',
 'config.http.ip_version',
 'config.http.dns_cache',
 'config.http.receive_buffer_bytes',
 'config.http.max_redirects',
])
const DIAGNOSTIC_HTTP_PATHS = new Set([
 'config.http.http_errors_as_warnings',
 'config.http.fail_noncritical_resources',
 'config.http.resource_timeout_as_warning',
 'config.http.content_check_error_limit',
 'config.http.traceparent',
 'config.http.traceparent_sampled',
])
const IDENTITY_PATHS = new Set([
 'config.base_url',
 'config.http.user_agent',
 'config.http.accept_language',
 'config.browser_emulation.mode',
 'config.browser_emulation.browser_type',
 'config.browser_emulation.browser_version',
 'config.browser_emulation.platform',
 'config.browser_emulation.language',
 'config.browser_emulation.custom_user_agent',
])

// The canonical group label for a config path, from the shared taxonomy.
function canonicalRuntimeGroupForPath(path: string): CanonicalRuntimeGroup | undefined {
 const id = getCanonicalGroupForPath(path)
 if (!id) return undefined
 return Object.entries(IMPORT_RUNTIME_GROUP_ID_BY_LABEL).find(([, groupId]) => groupId === id)?.[0] as CanonicalRuntimeGroup | undefined
}

export function resolveRuntimeSubgroup(path?: string, fallbackCategory?: string): string {
 if (!path) return fallbackCategory || 'General'
 if (path === 'config.base_url') return 'Target & identity'
 if (IDENTITY_PATHS.has(path)) return 'Browser identity'
 if (path.startsWith('config.run_logic.')) return 'Run logic'
 if (path.startsWith('config.pacing.quota.')) return 'Quota pacing'
 if (path.startsWith('config.pacing.')) return 'Pacing'
 if (path.startsWith('config.think_time.')) return 'Think time'
 if (path.startsWith('config.http.quic.')) return 'HTTP/3 & QUIC'
 if (
  [
   'config.http.connect_timeout_ms',
   'config.http.request_timeout_ms',
   'config.http.tls_timeout_ms',
   'config.http.idle_timeout_ms',
   'config.http.page_timeout_ms',
   'config.http.challenge_delay_ms',
  ].includes(path)
 ) {
  return 'Timeouts'
 }
 if (TRANSPORT_HTTP_PATHS.has(path)) return 'Protocol & connection pool'
 if (path.startsWith('config.web_runtime.network_simulation.') || path === 'config.web_runtime.source_ips') return 'Network simulation & source IPs'
 if (path.startsWith('config.http.tls.')) return 'TLS'
 if (path === 'config.http.proxy_mode' || path.startsWith('config.http.proxy.')) return 'Proxy'
 if (path.startsWith('config.http.auth.')) return 'HTTP authentication'
 if (path.startsWith('config.soap.ws_security.')) return 'SOAP WS-Security'
 if (path.startsWith('config.soap.')) return 'SOAP envelope & faults'
 if (DIAGNOSTIC_HTTP_PATHS.has(path)) return 'HTTP error policies & tracing'
 if (path.startsWith('config.http.')) return 'HTTP request defaults & cookies'
 if (path.startsWith('config.browser_emulation.') || path.startsWith('config.web_runtime.')) return 'Browser emulation & web runtime'
 if (path.startsWith('config.error_handling.')) return 'Error handling'
 if (path.startsWith('config.log.')) return 'Logging'
 if (path.startsWith('config.results.')) return 'Diagnostics'
 return fallbackCategory || 'Protocol behavior & session'
}

// The import review lists a field under its subgroup, so it shows the
// catalog's short label (pkg/dsl/config_catalog.go) with the unit.
function importFieldLabel(path: string, fallback?: string): string {
 return runtimeConfigFieldDisplayLabel(path, { short: true }) ?? fallback ?? path.replace(/^config\./, '').replace(/[._]/g, ' ')
}

// The import editor type of a catalog type: number is a non-negative number,
// signed (declared per row) any number.
const CATALOG_IMPORT_TYPES: Readonly<Record<string, string>> = {
 string: 'text', int: 'number', float: 'number', boolean: 'boolean', select: 'select', string_list: 'lines',
 key_value_map: 'key_value_map', object_list: 'object_list', object: 'object',
}

/** Catalog types the import review edits as a whole value: a key/value table or JSON. */
export const STRUCTURED_IMPORT_TYPES: ReadonlySet<string> = new Set(['key_value_map', 'object_list', 'object'])

/** The protocols a catalog row applies to, with the versioned HTTP spellings; undefined for a universal row. */
function catalogImportProtocols(protocols: readonly string[]): string[] | undefined {
 if (protocols.includes('*')) return undefined
 return protocols.includes('http') ? [...protocols, ...VERSIONED_HTTP_PROTOCOLS] : [...protocols]
}

/** Whether the catalog row for path applies to protocol; undefined for a path the catalog lacks. */
function catalogFieldAppliesTo(path: string, protocol: string): boolean | undefined {
 const field = runtimeConfigField(path)
 if (!field) return undefined
 const protocols = catalogImportProtocols(field.protocols)
 return !protocols || protocols.includes(protocol) || (protocol.startsWith('jms') && protocols.some(candidate => candidate.startsWith('jms')))
}

/**
 * The import POST refuses a typed literal for a catalog secret and for a row
 * the catalog marks import_reference (a value the import's masking hides, such
 * as a proxy username). Other always-sealed identities (the browser HTTP
 * credentials username) take a typed value at import: the catalog's sealed
 * marker is the override lifecycle's rule, not the import's.
 */
function importNeedsCredentialReference(field: { path?: string; secret?: boolean; type?: string }): boolean {
 if (field.type === 'object_list' || field.type === 'key_value_map' || field.type === 'object') return false
 return Boolean(field.secret) || Boolean(field.path && runtimeConfigField(field.path)?.import_reference)
}

function withCanonicalMetadata(raw: {
 category: string
 path: string
 label?: string
 type?: string
 options?: string[]
 protocols?: string[]
 secret?: boolean
 triState?: boolean
 credentialReference?: boolean
 readOnly?: boolean
 group?: CanonicalRuntimeGroup
 subgroup?: string
}): ImportRuntimeField {
 // Fold the legacy 1-field Proxy category into HTTP / Security, proxy & auth.
 const category = raw.category === 'Proxy' ? 'HTTP' : raw.category
 const group = raw.group || resolveCanonicalRuntimeGroup(category, raw.path)
 const subgroup = raw.subgroup || resolveRuntimeSubgroup(raw.path, category)
 // A row states only what the import editor narrows (a signed number, a
 // shorter option list); the type, options, protocols, tri-state and secret
 // marker come from the generated catalog.
 const catalog = runtimeConfigField(raw.path)
 const catalogOptions = catalog?.options?.filter(option => option.trim() !== '')
 return {
  ...raw,
  type: raw.type ?? (catalog ? CATALOG_IMPORT_TYPES[catalog.type] ?? 'text' : 'text'),
  options: raw.options ?? (catalogOptions?.length ? catalogOptions : undefined),
  protocols: raw.protocols ?? (catalog ? catalogImportProtocols(catalog.protocols) : undefined),
  triState: raw.triState ?? (catalog?.tri_state || undefined),
  secret: raw.secret ?? (catalog?.secret || undefined),
  // A catalog secret, or a row the catalog marks import_reference, takes a
  // new value only as a Credentials reference.
  credentialReference: raw.credentialReference ?? (catalog && importNeedsCredentialReference(catalog) ? true : undefined),
  label: importFieldLabel(raw.path, raw.label),
  category,
  group,
  groupId: IMPORT_RUNTIME_GROUP_ID_BY_LABEL[group],
  subgroup,
 }
}

/** An offline field row; its label, and unless it narrows them its type and options, come from the catalog. */
type OfflineImportRuntimeField = Omit<ImportRuntimeField, 'label' | 'groupId' | 'subgroup' | 'type'> & { label?: string; subgroup?: string; type?: string }

const EXPANDED_HTTP_AND_SOAP_FIELDS: Array<Omit<OfflineImportRuntimeField, 'group'> & { group?: CanonicalRuntimeGroup }> = [
 // 1. Target & identity
 { category: 'Target & identity', path: 'config.base_url' },

 // 2. Run logic & pacing
 { category: 'Run logic', path: 'config.run_logic.iterations' },
 { category: 'Run logic', path: 'config.run_logic.global_iterations' },
 { category: 'Run logic', path: 'config.run_logic.max_transactions' },
 { category: 'Run logic', path: 'config.run_logic.workload_model' },
 { category: 'Run logic', path: 'config.run_logic.max_in_flight' },
 { category: 'Run logic', path: 'config.run_logic.auto_transactions' },
 { category: 'Run logic', path: 'config.run_logic.termination_mode' },
 { category: 'Run logic', path: 'config.run_logic.block_scheduling' },
 { category: 'Run logic', path: 'config.run_logic.action_sequence' },
 { category: 'Pacing', path: 'config.pacing.type' },
 { category: 'Pacing', path: 'config.pacing.delay_ms' },
 { category: 'Pacing', path: 'config.pacing.min_delay_ms' },
 { category: 'Pacing', path: 'config.pacing.max_delay_ms' },
 { category: 'Pacing', path: 'config.pacing.interval_ms' },
 { category: 'Pacing', path: 'config.pacing.min_interval_ms' },
 { category: 'Pacing', path: 'config.pacing.max_interval_ms' },
 { category: 'Pacing', path: 'config.pacing.tps' },
 { category: 'Pacing', path: 'config.pacing.arrival_process' },
 { category: 'Pacing', path: 'config.pacing.burstiness' },
 { category: 'Pacing', path: 'config.pacing.seed', type: 'signed' },
 { category: 'Pacing', path: 'config.pacing.quota.tpm' },
 { category: 'Pacing', path: 'config.pacing.quota.rpm' },
 { category: 'Pacing', path: 'config.pacing.quota.estimated_tokens_per_request' },
 { category: 'Pacing', path: 'config.pacing.quota.burst_tokens' },
 { category: 'Pacing', path: 'config.pacing.quota.adaptive_aimd' },
 { category: 'Pacing', path: 'config.pacing.quota.default_tokens' },
 { category: 'Pacing', path: 'config.pacing.quota.headroom_ratio' },

 // 3. Think time
 { category: 'Think time', path: 'config.think_time.ignore' },
 { category: 'Think time', path: 'config.think_time.type' },
 { category: 'Think time', path: 'config.think_time.distribution' },
 { category: 'Think time', path: 'config.think_time.mean_ms' },
 { category: 'Think time', path: 'config.think_time.std_ms' },
 { category: 'Think time', path: 'config.think_time.min_ms' },
 { category: 'Think time', path: 'config.think_time.max_ms' },
 { category: 'Think time', path: 'config.think_time.min_percent' },
 { category: 'Think time', path: 'config.think_time.max_percent' },
 { category: 'Think time', path: 'config.think_time.multiplier' },
 { category: 'Think time', path: 'config.think_time.limit_ms' },
 { category: 'Think time', path: 'config.think_time.force' },

 // 4. Transport & connections
 { category: 'HTTP', path: 'config.http.version' },
 { category: 'HTTP', path: 'config.http.quic.handshake_timeout_ms' },
 { category: 'HTTP', path: 'config.http.quic.max_idle_timeout_ms' },
 { category: 'HTTP', path: 'config.http.quic.keep_alive_ms' },
 { category: 'HTTP', path: 'config.http.quic.broken_ttl_ms' },
 { category: 'HTTP', path: 'config.http.quic.alt_svc_cache' },
 { category: 'HTTP', path: 'config.http.connect_timeout_ms' },
 { category: 'HTTP', path: 'config.http.request_timeout_ms' },
 { category: 'HTTP', path: 'config.http.tls_timeout_ms' },
 { category: 'HTTP', path: 'config.http.idle_timeout_ms' },
 { category: 'HTTP', path: 'config.http.page_timeout_ms' },
 { category: 'HTTP', path: 'config.http.challenge_delay_ms' },
 { category: 'HTTP', path: 'config.http.max_conns_per_host' },
 { category: 'HTTP', path: 'config.http.max_idle_conns' },
 { category: 'HTTP', path: 'config.http.keep_alive' },
 { category: 'HTTP', path: 'config.http.max_redirects', type: 'signed' },
 { category: 'HTTP', path: 'config.http.ip_version' },
 { category: 'HTTP', path: 'config.http.dns_cache' },
 { category: 'HTTP', path: 'config.http.receive_buffer_bytes' },

 // 5. Security, proxy & auth
 { category: 'HTTP', path: 'config.http.tls.min_version', options: ['1.2', '1.3'] },
 { category: 'HTTP', path: 'config.http.tls.max_version', options: ['1.2', '1.3'] },
 { category: 'HTTP', path: 'config.http.tls.insecure_skip_verify' },
 { category: 'HTTP', path: 'config.http.tls.client_cert_file' },
 { category: 'HTTP', path: 'config.http.tls.client_key_file' },
 { category: 'HTTP', path: 'config.http.tls.ca_cert_file' },
 { category: 'HTTP', path: 'config.http.proxy_mode' },
 { category: 'HTTP', path: 'config.http.proxy.url' },
 { category: 'HTTP', path: 'config.http.proxy.pac_url' },
 { category: 'HTTP', path: 'config.http.proxy.username' },
 { category: 'HTTP', path: 'config.http.proxy.password' },
 { category: 'HTTP', path: 'config.http.proxy.no_proxy' },
 { category: 'HTTP', path: 'config.http.auth.type' },
 { category: 'HTTP', path: 'config.http.auth.username' },
 { category: 'HTTP', path: 'config.http.auth.password' },
 { category: 'HTTP', path: 'config.http.auth.token' },
 { category: 'HTTP', path: 'config.http.auth.domain' },
 { category: 'HTTP', path: 'config.http.auth.hosts' },
 { category: 'SOAP', path: 'config.soap.ws_security.username_token.username' },
 { category: 'SOAP', path: 'config.soap.ws_security.username_token.password' },
 { category: 'SOAP', path: 'config.soap.ws_security.username_token.password_type' },
 { category: 'SOAP', path: 'config.soap.ws_security.username_token.nonce' },
 { category: 'SOAP', path: 'config.soap.ws_security.username_token.created' },
 { category: 'SOAP', path: 'config.soap.ws_security.timestamp.ttl_seconds' },

 // 6. Protocol behavior & session
 { category: 'SOAP', path: 'config.soap.version' },
 { category: 'SOAP', path: 'config.soap.fault_handling.fail_on_fault' },
 { category: 'HTTP', path: 'config.http.user_agent' },
 { category: 'HTTP', path: 'config.http.accept_language' },
 { category: 'HTTP', path: 'config.http.accept_encoding' },
 { category: 'HTTP', path: 'config.http.traceparent' },
 { category: 'HTTP', path: 'config.http.traceparent_sampled' },
 { category: 'HTTP', path: 'config.http.cookies_enabled' },
 { category: 'HTTP', path: 'config.http.clear_cookies_per_iteration' },
 { category: 'HTTP', path: 'config.http.cache_enabled' },
 { category: 'HTTP', path: 'config.http.cache_max_unused_iterations' },
 { category: 'HTTP', path: 'config.http.cache_excluded_mime_types' },
 { category: 'HTTP', path: 'config.http.max_meta_refresh' },
 { category: 'HTTP', path: 'config.http.content_check_error_limit' },
 { category: 'HTTP', path: 'config.http.http_errors_as_warnings' },
 { category: 'HTTP', path: 'config.http.fail_noncritical_resources' },
 { category: 'HTTP', path: 'config.http.resource_timeout_as_warning' },
 { category: 'HTTP', path: 'config.http.legacy_html_checks' },
 { category: 'HTTP', path: 'config.http.html_parse_mode' },
 { category: 'HTTP', path: 'config.http.html_excluded_mime_types' },
 { category: 'HTTP', path: 'config.http.aura_recorded_failures' },
 { category: 'Browser emulation', path: 'config.browser_emulation.mode' },
 { category: 'Browser emulation', path: 'config.browser_emulation.browser_type' },
 { category: 'Browser emulation', path: 'config.browser_emulation.browser_version' },
 { category: 'Browser emulation', path: 'config.browser_emulation.platform' },
 { category: 'Browser emulation', path: 'config.browser_emulation.language' },
 { category: 'Browser emulation', path: 'config.browser_emulation.custom_user_agent' },
 { category: 'Browser emulation', path: 'config.browser_emulation.cache.clear_cache_for_new_user' },
 { category: 'Browser emulation', path: 'config.browser_emulation.cache.simulate_cache' },
 { category: 'Browser emulation', path: 'config.browser_emulation.cache.cache_content_urls' },
 { category: 'Browser emulation', path: 'config.browser_emulation.cache.check_newer_versions' },
 { category: 'Browser emulation', path: 'config.browser_emulation.cache.download_non_html_resources' },
 { category: 'Browser emulation', path: 'config.browser_emulation.cache.new_user_each_iteration' },
 { category: 'Browser emulation', path: 'config.browser_emulation.cache.simulate_prefetch' },
 { category: 'HTTP', path: 'config.web_runtime.network_simulation.mode' },
 { category: 'HTTP', path: 'config.web_runtime.network_simulation.preset' },
 { category: 'HTTP', path: 'config.web_runtime.network_simulation.bandwidth_kbps' },
 { category: 'HTTP', path: 'config.web_runtime.network_simulation.latency_ms' },
 { category: 'HTTP', path: 'config.web_runtime.network_simulation.jitter_ms' },
 { category: 'HTTP', path: 'config.web_runtime.network_simulation.packet_loss_pct' },
 { category: 'HTTP', path: 'config.web_runtime.streaming.mode' },
 { category: 'HTTP', path: 'config.web_runtime.streaming.buffer_size_seconds' },
 { category: 'HTTP', path: 'config.web_runtime.streaming.fixed_bitrate_kbps' },
 { category: 'HTTP', path: 'config.web_runtime.streaming.bandwidth_estimation' },
 { category: 'HTTP', path: 'config.web_runtime.data_formatting.auto_detect' },
 { category: 'HTTP', path: 'config.web_runtime.download_filters.mode' },
 { category: 'HTTP', path: 'config.web_runtime.download_filters.hosts' },
 { category: 'HTTP', path: 'config.web_runtime.source_ips' },

 // 7. Errors, logging & diagnostics
 { category: 'Error handling', path: 'config.error_handling.continue_on_error' },
 { category: 'Error handling', path: 'config.error_handling.snapshot_on_error' },
 { category: 'Error handling', path: 'config.error_handling.fail_transaction_on_error_message' },
 { category: 'Error handling', path: 'config.error_handling.max_retries' },
 { category: 'Error handling', path: 'config.error_handling.retry_delay_ms' },
 { category: 'Error handling', path: 'config.error_handling.retry_on' },
 { category: 'Error handling', path: 'config.error_handling.retry_backoff' },
 { category: 'Error handling', path: 'config.error_handling.honor_retry_after' },
 { category: 'Error handling', path: 'config.error_handling.retry_after_max_ms' },
 { category: 'Logging', path: 'config.log.level' },
 { category: 'Logging', path: 'config.log.error_buffer_bytes' },
 { category: 'Logging', path: 'config.log.max_response_bytes' },
 { category: 'Logging', path: 'config.log.on_error_only' },
 { category: 'Logging', path: 'config.log.redact_run_evidence', label: RUN_EVIDENCE_REDACTION_LABEL },
 { category: 'Logging', path: 'config.log.extended_options' },
 { category: 'Diagnostics', path: 'config.results.message_detail.mode' },
 { category: 'Diagnostics', path: 'config.results.message_detail.sample_rate' },
 { category: 'Diagnostics', path: 'config.results.message_detail.include_resources' },
 { category: 'Diagnostics', path: 'config.results.message_detail.max_items' },
 { category: 'Diagnostics', path: 'config.results.message_detail.max_item_bytes' },
 { category: 'Diagnostics', path: 'config.results.message_detail.max_total_bytes' },
 { category: 'Diagnostics', path: 'config.results.protocol_mix.max_fallback_ratio' },
 { category: 'Diagnostics', path: 'config.results.protocol_mix.max_quic_failure_ratio' },
 { category: 'Diagnostics', path: 'config.results.protocol_mix.min_samples' },
]

// The editable import-scope fields of the remaining protocol families
// (pkg/dsl/config_catalog.go), with the options the import POST accepts. They
// stand in for the served list until it arrives; the parity test checks them
// against the catalog. A catalog secret field takes a Credentials reference
// only when a new value is typed; the imported value stays as it is.
const PROTOCOL_FIELDS: OfflineImportRuntimeField[] = [
 // Kafka
 { category: 'Kafka', group: 'Target & identity', path: 'config.kafka.brokers' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.mock' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.auto_offset_reset' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.serialization' },
 { category: 'Kafka', group: 'Target & identity', path: 'config.kafka.schema_registry_url' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.schema_id' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.subject' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.profile' },
 { category: 'Kafka', group: 'Target & identity', path: 'config.kafka.client_id' },
 { category: 'Kafka', group: 'Target & identity', path: 'config.kafka.topic' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.consumer_group' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.consumer_transactions' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.isolation_level' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.acks' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.idempotence' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.transactional_id' },
 { category: 'Kafka', group: 'Transport & connections', path: 'config.kafka.compression' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.partition_strategy' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.partitions' },
 { category: 'Kafka', group: 'Transport & connections', path: 'config.kafka.timeout_ms' },
 { category: 'Kafka', group: 'Transport & connections', path: 'config.kafka.max_message_bytes' },
 { category: 'Kafka', group: 'Transport & connections', path: 'config.kafka.producer.retries' },
 { category: 'Kafka', group: 'Transport & connections', path: 'config.kafka.producer.linger_ms' },
 { category: 'Kafka', group: 'Transport & connections', path: 'config.kafka.producer.batch_bytes' },
 { category: 'Kafka', group: 'Transport & connections', path: 'config.kafka.producer.buffer_bytes' },
 { category: 'Kafka', group: 'Transport & connections', path: 'config.kafka.producer.admission_timeout_ms' },
 { category: 'Kafka', group: 'Transport & connections', path: 'config.kafka.producer.delivery_timeout_ms' },
 { category: 'Kafka', group: 'Transport & connections', path: 'config.kafka.producer.request_timeout_ms' },
 { category: 'Kafka', group: 'Transport & connections', path: 'config.kafka.producer.max_in_flight_requests' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.security_protocol' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.sasl_mechanism' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.sasl_username' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.sasl_password' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.sasl_password_secret' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.oauth_scope' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.oauth.mode', type: 'select', options: ['client_credentials'] },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.oauth.token_url' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.oauth.client_id' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.oauth.client_secret' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.oauth.client_secret_ref' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.oauth.scope' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.oauth.authentication_method' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.tls.min_version' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.tls.max_version' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.tls.insecure_skip_verify' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.tls.client_cert_file' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.tls.client_key_file' },
 { category: 'Kafka', group: 'Security, proxy & auth', path: 'config.kafka.tls.ca_cert_file' },
 { category: 'Kafka', group: 'Protocol behavior & session', path: 'config.kafka.schema' },
 // Diagnostics
 { category: 'Diagnostics', group: 'Errors, logging & diagnostics', path: 'config.observability.trace_carrier' },
 // JMS
 { category: 'JMS', group: 'Target & identity', path: 'config.jms.broker_url' },
 { category: 'JMS', group: 'Protocol behavior & session', path: 'config.jms.destination_type' },
 { category: 'JMS', group: 'Protocol behavior & session', path: 'config.jms.subscription' },
 { category: 'JMS', group: 'Transport & connections', path: 'config.jms.timeout_ms' },
 { category: 'JMS', group: 'Protocol behavior & session', path: 'config.jms.mock' },
 { category: 'JMS', group: 'Target & identity', path: 'config.jms.provider' },
 { category: 'JMS', group: 'Target & identity', path: 'config.jms.message_vpn' },
 { category: 'JMS', group: 'Security, proxy & auth', path: 'config.jms.username' },
 { category: 'JMS', group: 'Security, proxy & auth', path: 'config.jms.password' },
 { category: 'JMS', group: 'Target & identity', path: 'config.jms.client_id' },
 { category: 'JMS', group: 'Target & identity', path: 'config.jms.destination' },
 { category: 'JMS', group: 'Protocol behavior & session', path: 'config.jms.reply_to' },
 { category: 'JMS', group: 'Protocol behavior & session', path: 'config.jms.acknowledgement' },
 { category: 'JMS', group: 'Protocol behavior & session', path: 'config.jms.delivery_mode' },
 { category: 'JMS', group: 'Security, proxy & auth', path: 'config.jms.tls.ca_cert_secret' },
 { category: 'JMS', group: 'Security, proxy & auth', path: 'config.jms.tls.trust_store_ref' },
 { category: 'JMS', group: 'Security, proxy & auth', path: 'config.jms.tls.insecure_skip_verify' },
 // Event Hubs
 { category: 'Event Hubs', group: 'Target & identity', path: 'config.eventhubs.namespace' },
 { category: 'Event Hubs', group: 'Target & identity', path: 'config.eventhubs.event_hub' },
 { category: 'Event Hubs', group: 'Security, proxy & auth', path: 'config.eventhubs.auth_type' },
 { category: 'Event Hubs', group: 'Security, proxy & auth', path: 'config.eventhubs.connection_string' },
 { category: 'Event Hubs', group: 'Security, proxy & auth', path: 'config.eventhubs.connection_string_secret' },
 { category: 'Event Hubs', group: 'Protocol behavior & session', path: 'config.eventhubs.consumer_group' },
 { category: 'Event Hubs', group: 'Protocol behavior & session', path: 'config.eventhubs.consumer_mode' },
 { category: 'Event Hubs', group: 'Protocol behavior & session', path: 'config.eventhubs.checkpoint_container_url' },
 { category: 'Event Hubs', group: 'Transport & connections', path: 'config.eventhubs.processor_max_partitions' },
 { category: 'Event Hubs', group: 'Protocol behavior & session', path: 'config.eventhubs.owner_level' },
 { category: 'Event Hubs', group: 'Errors, logging & diagnostics', path: 'config.eventhubs.observe_partition_tail' },
 { category: 'Event Hubs', group: 'Errors, logging & diagnostics', path: 'config.eventhubs.tail_poll_interval_ms' },
 { category: 'Event Hubs', group: 'Protocol behavior & session', path: 'config.eventhubs.partition_key' },
 { category: 'Event Hubs', group: 'Protocol behavior & session', path: 'config.eventhubs.partition_id' },
 { category: 'Event Hubs', group: 'Protocol behavior & session', path: 'config.eventhubs.start_position' },
 { category: 'Event Hubs', group: 'Transport & connections', path: 'config.eventhubs.timeout_ms' },
 { category: 'Event Hubs', group: 'Protocol behavior & session', path: 'config.eventhubs.mock' },
 // gRPC
 { category: 'gRPC', group: 'Protocol behavior & session', path: 'config.grpc.proto_files' },
 { category: 'gRPC', group: 'Protocol behavior & session', path: 'config.grpc.use_reflection' },
 { category: 'gRPC', group: 'Security, proxy & auth', path: 'config.grpc.plain_text' },
 { category: 'gRPC', group: 'Transport & connections', path: 'config.grpc.max_recv_msg_size' },
 { category: 'gRPC', group: 'Transport & connections', path: 'config.grpc.timeout_ms' },
 { category: 'gRPC', group: 'Target & identity', path: 'config.grpc.authority' },
 // WebSocket
 { category: 'WebSocket', group: 'Protocol behavior & session', path: 'config.websocket.callback_interval_ms' },
 { category: 'WebSocket', group: 'Transport & connections', path: 'config.websocket.read_timeout_ms' },
 { category: 'WebSocket', group: 'Transport & connections', path: 'config.websocket.write_timeout_ms' },
 { category: 'WebSocket', group: 'Transport & connections', path: 'config.websocket.max_message_size' },
 { category: 'WebSocket', group: 'Protocol behavior & session', path: 'config.websocket.subprotocol' },
 { category: 'WebSocket', group: 'Target & identity', path: 'config.websocket.origin' },
 { category: 'WebSocket', group: 'Transport & connections', path: 'config.websocket.compression' },
 { category: 'WebSocket', group: 'Transport & connections', path: 'config.websocket.reconnect' },
 // Database
 { category: 'Database', group: 'Target & identity', path: 'config.database.driver', options: ['sqlite', 'postgres'] },
 { category: 'Database', group: 'Security, proxy & auth', path: 'config.database.dsn' },
 { category: 'Database', group: 'Security, proxy & auth', path: 'config.database.dsn_secret' },
 { category: 'Database', group: 'Transport & connections', path: 'config.database.max_open_conns' },
 { category: 'Database', group: 'Transport & connections', path: 'config.database.max_idle_conns' },
 { category: 'Database', group: 'Transport & connections', path: 'config.database.conn_max_lifetime_ms' },
 { category: 'Database', group: 'Transport & connections', path: 'config.database.query_timeout_ms' },
 { category: 'Database', group: 'Protocol behavior & session', path: 'config.database.max_rows' },
 { category: 'Database', group: 'Protocol behavior & session', path: 'config.database.read_only' },
 { category: 'Database', group: 'Protocol behavior & session', path: 'config.database.rollback_on_teardown' },
 // Network
 { category: 'Network', group: 'Target & identity', path: 'config.network.subprotocol' },
 { category: 'Network', group: 'Target & identity', path: 'config.network.host' },
 { category: 'Network', group: 'Target & identity', path: 'config.network.port' },
 { category: 'Network', group: 'Target & identity', path: 'config.network.address' },
 { category: 'Network', group: 'Transport & connections', path: 'config.network.timeout_ms' },
 { category: 'Network', group: 'Security, proxy & auth', path: 'config.network.tls' },
 { category: 'Network', group: 'Security, proxy & auth', path: 'config.network.username' },
 { category: 'Network', group: 'Security, proxy & auth', path: 'config.network.password' },
 { category: 'Network', group: 'Protocol behavior & session', path: 'config.network.from' },
 { category: 'Network', group: 'Protocol behavior & session', path: 'config.network.to' },
 { category: 'Network', group: 'Protocol behavior & session', path: 'config.network.base_dn' },
 // Appium
 { category: 'Appium', group: 'Target & identity', path: 'config.appium.server_url' },
 { category: 'Appium', group: 'Transport & connections', path: 'config.appium.session_timeout_ms' },
 { category: 'Appium', group: 'Transport & connections', path: 'config.appium.element_timeout_ms' },
 // Java HTTP
 { category: 'Java HTTP', group: 'Protocol behavior & session', path: 'config.java_http.codec' },
 { category: 'Java HTTP', group: 'Protocol behavior & session', path: 'config.java_http.helper_mode' },
 { category: 'Java HTTP', group: 'Protocol behavior & session', path: 'config.java_http.content_type' },
 { category: 'Java HTTP', group: 'Protocol behavior & session', path: 'config.java_http.accept' },
 { category: 'Java HTTP', group: 'Protocol behavior & session', path: 'config.java_http.body_encoding' },
 { category: 'Java HTTP', group: 'Protocol behavior & session', path: 'config.java_http.object_schema' },
 { category: 'Java HTTP', group: 'Protocol behavior & session', path: 'config.java_http.extractor_type' },
 { category: 'Java HTTP', group: 'Protocol behavior & session', path: 'config.java_http.preserve_binary_result' },
 // Java VUser (the runner command, harness, working directory, process cap
 // and enablement are operator-owned and not import settings)
 { category: 'Java VUser', group: 'Protocol behavior & session', path: 'config.java_vuser.classpath' },
 { category: 'Java VUser', group: 'Transport & connections', path: 'config.java_vuser.startup_timeout_ms' },
 { category: 'Java VUser', group: 'Transport & connections', path: 'config.java_vuser.action_timeout_ms' },
 { category: 'Java VUser', group: 'Protocol behavior & session', path: 'config.java_vuser.jdk_selection' },
 { category: 'Java VUser', group: 'Protocol behavior & session', path: 'config.java_vuser.jdk_home' },
 { category: 'Java VUser', group: 'Protocol behavior & session', path: 'config.java_vuser.additional_vm_parameters' },
 { category: 'Java VUser', group: 'Protocol behavior & session', path: 'config.java_vuser.use_xbootclasspath' },
 { category: 'Java VUser', group: 'Protocol behavior & session', path: 'config.java_vuser.dedicated_class_loader' },
 { category: 'Java VUser', group: 'Protocol behavior & session', path: 'config.java_vuser.skip_parameter_evaluation' },
 { category: 'Java VUser', group: 'Protocol behavior & session', path: 'config.java_vuser.param_left_brace' },
 { category: 'Java VUser', group: 'Protocol behavior & session', path: 'config.java_vuser.param_right_brace' },
 { category: 'Java VUser', group: 'Transport & connections', path: 'config.java_vuser.jvm_sharing' },
 { category: 'Java VUser', group: 'Transport & connections', path: 'config.java_vuser.vusers_per_jvm' },
 // SAP GUI
 { category: 'SAP GUI', group: 'Target & identity', path: 'config.sapgui.connection_string' },
 { category: 'SAP GUI', group: 'Target & identity', path: 'config.sapgui.client' },
 { category: 'SAP GUI', group: 'Target & identity', path: 'config.sapgui.language' },
 { category: 'SAP GUI', group: 'Security, proxy & auth', path: 'config.sapgui.username' },
 { category: 'SAP GUI', group: 'Security, proxy & auth', path: 'config.sapgui.password' },
 { category: 'SAP GUI', group: 'Protocol behavior & session', path: 'config.sapgui.auto_logon' },
 { category: 'SAP GUI', group: 'Protocol behavior & session', path: 'config.sapgui.session_behavior' },
 { category: 'SAP GUI', group: 'Transport & connections', path: 'config.sapgui.sync_timeout_ms' },
 // Browser
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.system_language' },
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.available_screen_width' },
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.available_screen_height' },
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.engine' },
 { category: 'Browser', group: 'Protocol behavior & session', path: 'config.browser.headless' },
 { category: 'Browser', group: 'Protocol behavior & session', path: 'config.browser.slow_mo_ms' },
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.user_agent' },
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.locale' },
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.timezone' },
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.device_profile' },
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.touch_mode' },
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.orientation' },
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.viewport.width' },
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.viewport.height' },
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.geolocation.latitude', type: 'signed' },
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.geolocation.longitude', type: 'signed' },
 { category: 'Browser', group: 'Target & identity', path: 'config.browser.geolocation.accuracy' },
 { category: 'Browser', group: 'Transport & connections', path: 'config.browser.quic' },
 { category: 'Browser', group: 'Errors, logging & diagnostics', path: 'config.browser.traceparent' },
 { category: 'Browser', group: 'Errors, logging & diagnostics', path: 'config.browser.client_metrics' },
 { category: 'Browser', group: 'Errors, logging & diagnostics', path: 'config.browser.capture_document_metrics' },
 { category: 'Browser', group: 'Errors, logging & diagnostics', path: 'config.browser.capture_interactions' },
 { category: 'Browser', group: 'Errors, logging & diagnostics', path: 'config.browser.experience_canary' },
 { category: 'Browser', group: 'Errors, logging & diagnostics', path: 'config.browser.ept_calibration' },
 { category: 'Browser', group: 'Errors, logging & diagnostics', path: 'config.browser.har_capture' },
 { category: 'Browser', group: 'Errors, logging & diagnostics', path: 'config.browser.har_sla_threshold_ms' },
 { category: 'Browser', group: 'Errors, logging & diagnostics', path: 'config.browser.capture_screenshots' },
 { category: 'Browser', group: 'Protocol behavior & session', path: 'config.browser.cache_enabled' },
 { category: 'Browser', group: 'Protocol behavior & session', path: 'config.browser.cache_content_urls' },
 { category: 'Browser', group: 'Protocol behavior & session', path: 'config.browser.check_newer_versions' },
 { category: 'Browser', group: 'Protocol behavior & session', path: 'config.browser.new_user_per_iteration' },
 { category: 'Browser', group: 'Protocol behavior & session', path: 'config.browser.download_resources' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.storage_state' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.http_credentials.username' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.http_credentials.password' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.http_credentials.origin' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.http_credentials.send' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.proxy.server' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.proxy.bypass' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.proxy.username' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.proxy.password' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.review_policy.allow_reviewed_javascript' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.review_policy.allow_review_required' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.session.strategy' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.session.preflight_url' },
 { category: 'Browser', group: 'Run logic & pacing', path: 'config.browser.session.start_gap_ms' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.session.jwt.login_url' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.session.jwt.client_id' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.session.jwt.private_key' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.session.jwt.audience' },
 { category: 'Browser', group: 'Security, proxy & auth', path: 'config.browser.session.jwt.start_url' },
]

// Settings DSL validation rejects whenever they hold a value (the catalog's
// clear_only rows, such as "is not supported by embedded java_http"). They
// stay clear-only offline and after a merge: a stored value can be removed,
// not typed.
export const IMPORT_CLEAR_ONLY_PATHS: ReadonlySet<string> = new Set(
 RUNTIME_CONFIG_FIELDS.filter(field => field.clear_only && field.scopes.includes('import')).map(field => field.path),
)

// Structured settings the import review lists for inspection only; they are
// edited in Author after import. Run blocks stay script-authored, and these
// lists nest schedules, exports, certificates or identities that a one-field
// editor would handle badly. Every other structured setting is editable: a
// key/value map in a key/value table, a list or object as JSON.
export const IMPORT_REVIEW_ONLY_PATHS: ReadonlySet<string> = new Set([
 'config.run_logic.blocks',
 'config.pacing.rate_stages',
 'config.web_runtime.data_formatting.chain',
 'config.results.property_analytics',
 'config.results.csv_exports',
 'config.observability.external_metrics',
 'config.native_services.live_tables',
 'config.java_vuser.classpath_assets',
 'config.browser.client_certificates',
 'config.browser.session.identities',
])

// The review category of a structured setting, as the import POST files it
// (defaultImportCategoryForCatalogMeta in pkg/api/handlers_import_settings.go).
const STRUCTURED_CATEGORY_PREFIXES: Array<[string, string]> = [
 ['config.soap.', 'SOAP'], ['config.web_runtime.', 'HTTP'], ['config.http.', 'HTTP'], ['config.run_logic.', 'Run logic'],
 ['config.pacing.', 'Pacing'], ['config.results.', 'Diagnostics'], ['config.observability.', 'Diagnostics'],
 ['config.browser.', 'Browser'], ['config.kafka.', 'Kafka'], ['config.jms.', 'JMS'], ['config.grpc.', 'gRPC'],
 ['config.appium.', 'Appium'], ['config.java_vuser.', 'Java VUser'], ['config.java_http.', 'Java HTTP'],
 ['config.native_services.', 'Native services'],
]

const GROUP_LABEL_BY_ID = Object.fromEntries(RUNTIME_CONFIG_GROUPS.map(group => [group.id, group.label])) as Record<CanonicalRuntimeGroupId, CanonicalRuntimeGroup>

// Every import-scope map, list and object setting of the catalog, so none is
// left without a row: editable, clear-only or review-only.
const STRUCTURED_FIELDS: OfflineImportRuntimeField[] = RUNTIME_CONFIG_FIELDS
 .filter(field => field.scopes.includes('import') && STRUCTURED_IMPORT_TYPES.has(field.type))
 .map(field => ({
  category: STRUCTURED_CATEGORY_PREFIXES.find(([prefix]) => field.path.startsWith(prefix))?.[1] ?? GROUP_LABEL_BY_ID[field.group],
  group: GROUP_LABEL_BY_ID[field.group],
  path: field.path,
  readOnly: IMPORT_REVIEW_ONLY_PATHS.has(field.path) || undefined,
 }))

function buildStaticCatalog(): ImportRuntimeField[] {
 const byPath = new Map<string, ImportRuntimeField>()
 for (const entry of EXPANDED_HTTP_AND_SOAP_FIELDS) {
  const normalized = withCanonicalMetadata(entry)
  const existing = byPath.get(normalized.path)
  byPath.set(normalized.path, existing ? { ...existing, ...normalized } : normalized)
 }
 for (const entry of [...PROTOCOL_FIELDS, ...STRUCTURED_FIELDS]) {
  const normalized = withCanonicalMetadata(entry)
  if (!runtimeSettingEffects[normalized.path]) {
   runtimeSettingEffects[normalized.path] = `Configures ${normalized.label.toLowerCase()} (${normalized.path.replace(/^config\./, '')}) during replay.`
  }
  const existing = byPath.get(normalized.path)
  byPath.set(normalized.path, existing ? { ...existing, ...normalized } : normalized)
 }
 for (const path of IMPORT_CLEAR_ONLY_PATHS) {
  const field = byPath.get(path)
  if (field) byPath.set(path, { ...field, clearOnly: true })
 }
 return [...byPath.values()]
}

export const importRuntimeFields: Field[] = buildStaticCatalog()

function normalizeRemoteFieldType(type?: string): string {
 switch (type) {
  case 'int':
  case 'float':
  case 'number':
   return 'number'
  case 'signed':
   return 'signed'
  case 'boolean':
   return 'boolean'
  case 'select':
   return 'select'
  case 'string_list':
  case 'lines':
   return 'lines'
  case 'key_value_map':
  case 'object_list':
  case 'object':
   return type
  default:
   return 'text'
 }
}

// The editor renders its own Default (unset) entry, and the import POST accepts
// "" as unset, so a listed blank option would only render a second blank row.
const selectableOptions = (options?: string[]) => options?.filter(option => option.trim() !== '')

// Selects whose offline option list is deliberately narrower than the served
// catalog list. An imported value outside the list still shows via
// preservedOption and resubmits unchanged; it just cannot be newly chosen.
export const IMPORT_NARROWED_SELECT_PATHS: ReadonlySet<string> = new Set([
 'config.http.tls.min_version',
 'config.http.tls.max_version',
 'config.database.driver',
])

export function mergeImportRuntimeFields(
 remoteFields?: RemoteImportRuntimeField[] | null,
 baseFields: ImportRuntimeField[] = importRuntimeFields,
): ImportRuntimeField[] {
 if (!remoteFields?.length) return baseFields
 const byPath = new Map<string, ImportRuntimeField>(baseFields.map(field => [field.path, { ...field }]))
 for (const remote of remoteFields) {
  // A secret field stays editable: its imported value is script-sourced and
  // resubmits unchanged, and the import POST takes a new value only as a
  // Credentials reference ({{secret.*}}), so it is offered as one.
  if (!remote?.path) continue
  const existing = byPath.get(remote.path)
  const remoteOptions = selectableOptions(remote.options)
  if (existing) {
   // The server validates a select against exactly the options it serves, so
   // they replace the offline list instead of widening it. TLS stays narrowed
   // to the versions the guided migration supports, and the database driver to
   // the drivers the runtime registers (pkg/protocol/database: pgx and sqlite).
   const keepRestrictedOptions = IMPORT_NARROWED_SELECT_PATHS.has(remote.path)
   const remoteGroup = remote.group || remote.group_id
   const resolvedGroup = remoteGroup ? resolveCanonicalRuntimeGroup(remoteGroup, remote.path) : existing.group
   // The served category and type are the ones the POST validates against,
   // so they replace the offline ones. A setting the generated catalog names
   // keeps that catalog's label (the server's own source), so every surface
   // names it alike; otherwise the served label wins. Two offline narrowings stay:
   // a select of the values DSL validation accepts for a setting served as
   // free text, and the offline editor of a setting served as another
   // structured type (a map is also an object).
   const servedType = remote.type ? normalizeRemoteFieldType(remote.type) : existing.type
   const keepsOfflineType = (servedType === 'text' && existing.type === 'select' && !!existing.options?.length)
    || (STRUCTURED_IMPORT_TYPES.has(servedType) && STRUCTURED_IMPORT_TYPES.has(existing.type))
   const type = keepsOfflineType ? existing.type : servedType
   const mergedOptions = type !== existing.type
    ? remoteOptions
    : keepRestrictedOptions || !remoteOptions?.length ? existing.options : remoteOptions
   byPath.set(remote.path, {
    ...existing,
    category: remote.category ? (remote.category === 'Proxy' ? 'HTTP' : remote.category) : existing.category,
    label: importFieldLabel(remote.path, remote.label ? runtimeConfigLabelWithUnit(remote.label, remote.unit) : existing.label),
    type,
    group: resolvedGroup,
    groupId: IMPORT_RUNTIME_GROUP_ID_BY_LABEL[resolvedGroup],
    options: mergedOptions,
    protocols: existing.protocols || remote.protocols,
    triState: existing.triState ?? remote.tri_state,
    credentialReference: existing.credentialReference || importNeedsCredentialReference(remote) || undefined,
    clearOnly: existing.clearOnly || remote.clear_only || IMPORT_CLEAR_ONLY_PATHS.has(remote.path) || undefined,
   })
   continue
  }
  const rawCategory = remote.category === 'Proxy' ? 'HTTP' : remote.category || remote.group || 'HTTP'
  const group = resolveCanonicalRuntimeGroup(remote.group || remote.group_id || rawCategory, remote.path)
  const subgroup = remote.subgroup || resolveRuntimeSubgroup(remote.path, rawCategory)
  const label = importFieldLabel(remote.path, remote.label ? runtimeConfigLabelWithUnit(remote.label, remote.unit) : remote.label)
  if (!runtimeSettingEffects[remote.path]) {
   runtimeSettingEffects[remote.path] = `Configures ${label.toLowerCase()} (${remote.path.replace(/^config\./, '')}) during replay.`
  }
  byPath.set(remote.path, {
   category: rawCategory,
   group,
   groupId: IMPORT_RUNTIME_GROUP_ID_BY_LABEL[group],
   subgroup,
   path: remote.path,
   label,
   type: normalizeRemoteFieldType(remote.type),
   options: remoteOptions,
   protocols: remote.protocols,
   triState: remote.tri_state,
   credentialReference: importNeedsCredentialReference(remote) || undefined,
   clearOnly: remote.clear_only || IMPORT_CLEAR_ONLY_PATHS.has(remote.path) || undefined,
   readOnly: IMPORT_REVIEW_ONLY_PATHS.has(remote.path) || undefined,
  })
 }
 return [...byPath.values()]
}

const remoteFieldsResponse = (remote: unknown): RemoteImportRuntimeField[] | null => Array.isArray(remote)
 ? remote as RemoteImportRuntimeField[]
 : remote && typeof remote === 'object' && Array.isArray((remote as RemoteImportRuntimeFieldsEnvelope).fields)
   ? (remote as RemoteImportRuntimeFieldsEnvelope).fields!
   : null

const importFieldsEndpoint = (protocol?: string) => `/scripts/import/settings/fields${protocol ? `?protocol=${encodeURIComponent(protocol)}` : ''}`

// One successful request per protocol per page load. A failed or malformed
// response resolves to null and is not kept, so the next review retries; the
// parity-tested offline catalog stays in use meanwhile.
const protocolFieldRequests = new Map<string, Promise<RemoteImportRuntimeField[] | null>>()

export function loadImportRuntimeFieldsForProtocol(
 protocol: string,
 fetcher: (endpoint: string) => Promise<unknown> = endpoint => request<unknown>(endpoint),
): Promise<RemoteImportRuntimeField[] | null> {
 const key = protocol.trim().toLowerCase()
 let pending = protocolFieldRequests.get(key)
 if (!pending) {
  const attempt = Promise.resolve()
   .then(() => fetcher(importFieldsEndpoint(key)))
   .then(remoteFieldsResponse, () => null)
   .then(fields => {
    if (!fields && protocolFieldRequests.get(key) === attempt) protocolFieldRequests.delete(key)
    return fields
   })
  pending = attempt
  protocolFieldRequests.set(key, attempt)
 }
 return pending
}

export function resetImportRuntimeFieldRequests(): void {
 protocolFieldRequests.clear()
}

/** Field metadata the server serves for this protocol, or undefined while loading or offline. */
export function useImportRuntimeFields(protocol?: string): RemoteImportRuntimeField[] | undefined {
 const [loaded, setLoaded] = useState<{ protocol: string; fields: RemoteImportRuntimeField[] } | null>(null)
 useEffect(() => {
  if (!protocol) return
  let active = true
  void loadImportRuntimeFieldsForProtocol(protocol).then(fields => {
   if (active && fields?.length) setLoaded({ protocol, fields })
  })
  return () => { active = false }
 }, [protocol])
 return loaded && loaded.protocol === protocol ? loaded.fields : undefined
}

export const readSetting = (script: ScriptDefinition, path: string): unknown => {
 if (path === 'config.log.extended_options') {
  const ext = script.config?.log?.extended_options as unknown
  if (ext && typeof ext === 'object' && !Array.isArray(ext)) return undefined
 }
 const value = path.split('.').reduce<unknown>((v, key) => v && typeof v === 'object' ? (v as Record<string, unknown>)[key] : undefined, script)
 // Zero percentage is executable (including an explicit 0–0 range), and Go
 // omits zero-valued bounds from JSON. It is not an unavailable source value.
 if (value === undefined && script.config?.think_time?.type === 'random_percentage' && ['config.think_time.min_percent', 'config.think_time.max_percent'].includes(path)) return 0
 return value
}

/** Source keys the importer never evaluated: their file has no recorded classification. */
export const PROFILE_NOT_SELECTED_GROUP = 'Profile not selected'
const statuses = ['Requires decision', 'Mapped for replay', 'Preserved only', 'Not applicable', PROFILE_NOT_SELECTED_GROUP]
const groupForStatus = (status: string) => status === 'non_applicable' ? statuses[3] : status === 'executed' || status === 'mapped' ? statuses[1] : status === 'compatibility_only' ? statuses[2] : statuses[0]
const parityFallbackNote = (group: string, concept: string, path?: string, label?: string) => {
 const subject = label || concept
 const effect = path && runtimeSettingEffects[path]
 if (group === statuses[1]) return `The importer mapped source ${concept} to ${subject}. ${effect || 'This setting affects replay behavior.'} Verify the draft value against the source before replay.`
 if (group === statuses[2]) return `Source ${concept} is retained for reference but is not applied to ${subject} during replay. ${effect || 'Review whether the draft needs an equivalent setting.'}`
 if (group === statuses[3]) return `Source ${concept} was marked not applicable to this replay. ${effect ? `The draft ${subject} still ${effect.charAt(0).toLowerCase()}${effect.slice(1)}` : 'Confirm this source behavior is not needed.'}`
 return `The importer could not confirm a replay mapping for source ${concept}${path ? ` to ${subject}` : ''}. ${effect || 'The source behavior may need an explicit replacement.'} Review the source behavior and adjust the draft before replay.`
}
const sourceFallbackNote = (file: string, section: string, key: string, group: string, profileKnown: boolean) => {
 const source = `${key} in ${file} / ${section}`
 if (group === PROFILE_NOT_SELECTED_GROUP) return `${source} is preserved for audit and was not evaluated: ${profileKnown ? 'its file was not the selected runtime profile at import' : 'this import recorded no classification for its runtime files'}.`
 if (group === statuses[3]) return `${source} was marked not applicable to replay; its value is retained for inspection.`
 if (group === statuses[2]) return `${source} is preserved as source evidence, but no editable replay destination was identified. Check whether its behavior is needed.`
 if (group === statuses[1]) return `${source} is reported as mapped, but the importer did not identify an editable destination here. Verify the mapped behavior in the draft.`
 return `${source} has no confirmed replay mapping or editable destination. Check whether the draft needs an equivalent behavior before replay.`
}

export type RuntimeSettingRow = {
 id: string
 category: string
 group: CanonicalRuntimeGroup
 subgroup?: string
 label: string
 path?: string
 imported: string
 importedSummary?: string
 sourceKeys?: string[]
 note: string
 field?: Field
}

const sourceAliases: Record<string, string[]> = {
 'config.results.message_detail.mode': ['EnableSnapshotsInReplay'],
 'config.results.message_detail.sample_rate': [],
 'config.results.message_detail.include_resources': ['SaveSnapshotResources'],
 'config.http.receive_buffer_bytes': ['NetBufSize'],
 'config.http.max_meta_refresh': ['MaxSelfMetaRefreshCount'],
 'config.http.content_check_error_limit': ['MaxErrorMatchesAsERRORS'],
 'config.log.error_buffer_bytes': ['AutoLogBufferSize'],
 'config.http.http_errors_as_warnings': ['HttpErrorsAsWarnings'],
 'config.http.fail_noncritical_resources': ['FailNonCriticalItem'],
 'config.http.resource_timeout_as_warning': ['ResourcePageTimeoutIsWarning'],
 'config.http.legacy_html_checks': ['EnableChecks'],
 'config.http.dns_cache': ['EnableIPCache'],
 'config.http.challenge_delay_ms': ['Retry401ThinkTime'],
 'config.error_handling.fail_transaction_on_error_message': ['FailTransOnErrorMsg'],
 'config.browser_emulation.cache.clear_cache_for_new_user': ['ClearCacheForSimulateNewUser'],
 'config.log.max_response_bytes': ['LogMaxResponseSize'],

 'config.http.accept_language': ['AcceptLanguage', 'BrowserAcceptLanguage', 'Language'],
 'config.http.accept_encoding': ['AcceptEncoding', 'BrowserAcceptEncoding', 'UseGzip'],
 'config.browser_emulation.custom_user_agent': ['UseCustomAgent', 'CustomUserAgent', 'UserAgent', 'BrowserUserAgent', 'UseBrowserAgent'],
 'config.browser_emulation.browser_type': ['BrowserType', 'Browser_Type', 'UserBrowserType'],
 'config.browser_emulation.browser_version': ['BrowserVer', 'BrowserVersion', 'UserBrowserVersion'],
 'config.browser_emulation.platform': ['BrowserPlatform', 'Platform'],
 'config.browser_emulation.language': ['BrowserAcceptLanguage', 'BrowserLanguageCode', 'Language', 'AcceptLanguage'],
 'config.browser_emulation.cache.simulate_cache': ['SimulateCache', 'CacheEnabled'],
 'config.browser_emulation.cache.cache_content_urls': ['CacheHtmlPages', 'CacheContentURLs', 'CacheURLsRequiringContent'],
 'config.browser_emulation.cache.check_newer_versions': ['CacheAlwaysCheckForNewerPages', 'CheckNewerVersions', 'CheckForNewerPages', 'CheckNewerVersion'],
 'config.browser_emulation.cache.new_user_each_iteration': ['SimulateNewUser', 'NewUserEachIteration', 'NewUserPerIteration'],
 'config.browser_emulation.cache.download_non_html_resources': ['SearchForImages', 'DownloadNonHtmlResources'],
 'config.browser_emulation.cache.simulate_prefetch': ['SimulatePrefetchPrerender', 'SimulatePrefetch', 'Prefetch'],
 'config.http.proxy_mode': ['ProxyMode', 'ProxyUseProxy', 'ProxyUseProxyServer', 'ProxyUseBrowser', 'ProxyUseAutoConfigScript'],
 'config.http.proxy.url': ['ProxyURL', 'ProxyHTTPHost', 'ProxyHTTPPort', 'ProxyHTTPSHost', 'ProxyHTTPSPort', 'ProxyUseSame'],
 'config.http.proxy.pac_url': ['ProxyAutoConfigScriptURL', 'ProxyPACURL'],
 'config.http.proxy.username': ['ProxyUserName', 'ProxyUsername'],
 'config.http.proxy.no_proxy': ['ProxyNoLocal', 'ProxyBypass', 'NoProxy'],
 // Secret rows take only their own keys, never the parent proxy/auth
 // concept's whole key set. The enterprise-archive importer reads the proxy
 // password from ProxyPassword or Password in the proxy section, and the basic
 // auth password from [Authentication] Password; no RTS key carries a bearer token.
 'config.http.proxy.password': ['ProxyPassword', 'Password', 'ProxyPasswordIsEncrypted'],
 'config.http.auth.password': ['Password'],
 'config.http.auth.token': [],
 'config.http.version': ['HTTPVersion', 'HTTPVer', 'EnableHTTP2', 'HTTP2Enabled'],
 'config.http.connect_timeout_ms': ['ConnectTimeout'],
 'config.http.request_timeout_ms': ['ReceiveTimeout', 'StepDownloadTimeout'],
 'config.http.idle_timeout_ms': ['KeepAliveTimeout'],
 'config.http.page_timeout_ms': ['PageDownloadTimeout'],
 'config.http.ip_version': ['IPVersionPolicy'],
 'config.http.cache_max_unused_iterations': ['DeleteCacheUnreferencedIterations'],
 'config.http.html_parse_mode': ['ParseHtmlContentType'],
 'config.http.max_redirects': ['MaxRedirections', 'MaxRedirectionDepth'],
 'config.http.keep_alive': ['KeepAlive'],
 'config.http.max_conns_per_host': ['MaxConnectionsPerHost', 'MaxConnections', 'MaxConnectionsPerHostHTTP'],
 'config.log.level': ['Level', 'LogOptions', 'LogLevel'],
 'config.log.on_error_only': ['OnErrorOnly', 'LogOnError', 'LogOnErrorOnly', 'AutoLog'],
 'config.log.extended_options': ['ExtendedOptions', 'ExtendedLogOptions', 'ParameterSubstitution', 'DataReturned', 'AdvancedTrace', 'MsgClassParameters', 'MsgClassData', 'MsgClassFull'],
 'config.think_time.type': ['Options'],
 'config.think_time.ignore': ['Options', 'Ignore', 'IgnoreThinkTime'],
 'config.think_time.multiplier': ['Options', 'Factor', 'Multiplier', 'MultiplyRecordedThinkTimeBy'],
 'config.think_time.limit_ms': ['LimitFlag', 'Limit', 'LimitMs', 'LimitThinkTimeMs'],
 'config.think_time.min_percent': ['ThinkTimeRandomLow'],
 'config.think_time.max_percent': ['ThinkTimeRandomHigh'],
 'config.pacing.type': ['Mode', 'PacingMode', 'IterationPace', 'RunLogicPaceType'],
 'config.pacing.interval_ms': ['IntervalMs', 'Interval', 'StartEvery', 'RunLogicPaceConstTime'],
 'config.pacing.delay_ms': ['DelayMs', 'Delay', 'StartEvery', 'RunLogicPaceConstAfterTime'],
 'config.pacing.min_interval_ms': ['MinIntervalMs', 'MinInterval', 'RandomMin', 'RunLogicRandomPaceMin'],
 'config.pacing.max_interval_ms': ['MaxIntervalMs', 'MaxInterval', 'RandomMax', 'RunLogicRandomPaceMax'],
 'config.pacing.min_delay_ms': ['MinDelayMs', 'MinDelay', 'RandomMin', 'RunLogicAfterPaceMin'],
 'config.pacing.max_delay_ms': ['MaxDelayMs', 'MaxDelay', 'RandomMax', 'RunLogicAfterPaceMax'],
}

const EXTENDED_LOG_SOURCE_OPTION_BY_KEY: Record<string, string> = {
 parametersubstitution: 'parameter_substitution',
 msgclassparameters: 'parameter_substitution',
 datareturned: 'data_returned',
 msgclassdata: 'data_returned',
 advancedtrace: 'advanced_trace',
 msgclassfull: 'advanced_trace',
}

const BROWSER_EMULATION_CATALOG_TYPES = new Set(
 (runtimeConfigField('config.browser_emulation.browser_type')?.options ?? ['chrome', 'edge', 'firefox', 'safari', 'ie'])
  .map(option => option.trim().toLowerCase()),
)

function promotedDormantDraftSuffix(script: ScriptDefinition, path: string | undefined, sourceKey: string): string | null {
 if (!path) return null
 const protocol = (script.protocol || '').trim().toLowerCase()
 if (protocol && catalogFieldAppliesTo(path, protocol) === false) return null
 if (path === 'config.log.error_buffer_bytes') {
  const rawLevel = typeof script.config?.log?.level === 'string' ? script.config.log.level : ''
  if (script.config?.log?.on_error_only !== true || rawLevel === 'disabled') return null
 }
 if (path === 'config.results.message_detail.include_resources') {
  const mode = (script.config?.results?.message_detail?.mode || '').trim().toLowerCase()
  if (!mode || mode === 'off') return null
 }
 if (
  path === 'config.browser_emulation.browser_type'
  || path === 'config.browser_emulation.browser_version'
  || path === 'config.browser_emulation.platform'
 ) {
  const emu = script.config?.browser_emulation
  const browserType = (emu?.browser_type || '').trim().toLowerCase()
  if ((emu?.mode || '').trim().toLowerCase() !== 'specific' || !BROWSER_EMULATION_CATALOG_TYPES.has(browserType)) return null
 }
 if (path === 'config.http.idle_timeout_ms' && script.config?.http?.keep_alive === false) {
  return null
 }
 if (
  path === 'config.http.cache_max_unused_iterations'
  || path === 'config.browser_emulation.cache.check_newer_versions'
 ) {
  const simCache = script.config?.browser_emulation?.cache?.simulate_cache
  const httpCache = script.config?.http?.cache_enabled
  if (protocol !== 'browser' && (simCache === false || (simCache === undefined && httpCache === false))) return null
 }
 if (
  path === 'config.browser.cache_content_urls'
  || path === 'config.browser_emulation.cache.cache_content_urls'
 ) {
  if (protocol === 'browser') {
   if (script.config?.browser?.cache_enabled === false) return null
  } else {
   const simCache = script.config?.browser_emulation?.cache?.simulate_cache
   const httpCache = script.config?.http?.cache_enabled
   if (simCache === false || (simCache === undefined && httpCache === false)) return null
  }
 }
 if (
  path === 'config.browser_emulation.cache.clear_cache_for_new_user'
  && script.config?.browser_emulation?.cache?.new_user_each_iteration === false
 ) {
  return null
 }
 const current = readSetting(script, path)
 if (path === 'config.log.extended_options') {
  if (!Array.isArray(current) || current.length === 0) return null
  const rawLevel = typeof script.config?.log?.level === 'string' ? script.config.log.level : ''
  const trimmedLowerLevel = rawLevel.trim().toLowerCase()
  const isDisabled = rawLevel === 'disabled'
  const isExtended = rawLevel === 'extended'
  const onErrorOnly = script.config?.log?.on_error_only === true
  const retainsSuccessBody = trimmedLowerLevel === 'extended'
  const capturesHttpNetworkTrace = HTTP_FAMILY_PROTOCOLS.includes(protocol) && (trimmedLowerLevel === 'extended' || onErrorOnly)
  const optionSuffix = (opt: string): string | null => {
   if (opt === 'data_returned') {
    if (isDisabled) return null
    if (retainsSuccessBody) return 'active in draft'
    return onErrorOnly ? 'active on errors in draft' : 'active on sequence/replay errors in draft'
   }
   if (opt === 'parameter_substitution') {
    if (isDisabled) return null
    return isExtended || onErrorOnly ? 'active in draft' : 'active on sequence/replay errors in draft'
   }
   if (opt === 'advanced_trace') {
    if ((!isDisabled && (isExtended || onErrorOnly)) || capturesHttpNetworkTrace) return 'active in draft'
    if (isDisabled) return null
    return 'active on sequence/replay errors in draft'
   }
   return null
  }
  const normalizedOptions = current
   .filter((opt): opt is string => typeof opt === 'string')
   .map(opt => opt.trim())
  const compactKey = sourceKey.trim().toLowerCase().replace(/[^a-z0-9]/g, '')
  const mappedOpt = EXTENDED_LOG_SOURCE_OPTION_BY_KEY[compactKey]
  if (mappedOpt) return normalizedOptions.includes(mappedOpt) ? optionSuffix(mappedOpt) : null
  const activeSuffixes = normalizedOptions.map(optionSuffix).filter((suffix): suffix is string => suffix !== null)
  if (activeSuffixes.includes('active in draft')) return 'active in draft'
  if (activeSuffixes.includes('active on errors in draft')) return 'active on errors in draft'
  if (activeSuffixes.includes('active on sequence/replay errors in draft')) return 'active on sequence/replay errors in draft'
  return null
 }
 if (current === undefined || current === null || current === '') return null
 if (Array.isArray(current)) return current.length > 0 ? 'active in draft' : null
 if (typeof current === 'number') return current !== 0 ? 'active in draft' : null
 if (typeof current === 'boolean') {
  if (path === 'config.java_vuser.use_xbootclasspath') return current ? 'active in draft' : null
  if (path === 'config.error_handling.fail_transaction_on_error_message' && !HTTP_FAMILY_PROTOCOLS.includes(protocol)) {
   return current ? 'active in draft' : null
  }
  return current ? 'active in draft' : 'explicitly disabled in draft'
 }
 if (typeof current === 'string') return current.trim().length > 0 ? 'active in draft' : null
 if (typeof current === 'object') {
  return Object.values(current as Record<string, unknown>).some(
   value => value !== undefined && value !== null && value !== '' && value !== 0 && value !== false,
  ) ? 'active in draft' : null
 }
 return 'active in draft'
}

export function runtimeSettingRows(
 script: ScriptDefinition,
 customFields?: RemoteImportRuntimeField[],
): Record<string, RuntimeSettingRow[]> {
 const activeFields = customFields ? mergeImportRuntimeFields(customFields, importRuntimeFields) : importRuntimeFields
 const metadata = script.metadata?.import
 const parity = getImportSummary(metadata).runtimeSettingsParity
 const sourceFiles = readImportedRuntimeFiles(metadata)
 const dispositions = readImportedRuntimeSettingDispositions(metadata)
 const groups: Record<string, RuntimeSettingRow[]> = Object.fromEntries(statuses.map(s => [s, []]))
 const covered = new Set<string>()
 for (const entry of parity) {
  if (['runtime_unmapped', 'runtime_non_applicable'].includes(entry.id) && Object.keys(dispositions).length) continue
  const group = groupForStatus(entry.status)
  const paths = entry.fields?.length ? [...new Set(entry.fields.flatMap(path => {
   const exact = activeFields.find(f => f.path === path)
   const descendants = activeFields.filter(f => f.path.startsWith(`${path}.`))
   return exact ? [path] : descendants.length ? descendants.map(f => f.path) : [path]
  }))] : [undefined]
  for (const path of paths) {
   if (path && !settingIsRelevant(script, path, true)) continue
   const field = activeFields.find(f => f.path === path)
   const source: string[] = []
   const values: string[] = []
   const matchedSourceKeys: string[] = []
   const dormantSource: string[] = []
   const dormantValues: string[] = []
   const dormantCoveredKeys: string[] = []
   for (const [file, sections] of Object.entries(dispositions)) for (const [section, keys] of Object.entries(sections)) for (const [key, disposition] of Object.entries(keys)) {
    const aliases = path ? sourceAliases[path] : undefined
    const destinationMatch = path && disposition.fields?.some(destination => path === destination || path.startsWith(`${destination}.`))
    const aliasMatch = aliases?.some(alias => alias.toLowerCase() === key.toLowerCase())
    if (disposition.parity_id === entry.id && (!path || aliasMatch || (!aliases && destinationMatch))) {
     const value = sourceFiles[file]?.[section]?.[key]
     if (value === undefined) continue
     const sourceIdentity = `${file}/${section}/${key}`
     const formattedSource = `${key}: ${value === '' ? '(empty)' : value} (${file} / ${section})`
     const displayed = value === '' ? '(empty)' : field?.type === 'boolean' && ['0', '1', 'true', 'false'].includes(value.toLowerCase()) ? ['1', 'true'].includes(value.toLowerCase()) ? 'Enabled' : 'Disabled' : value
     // These LoadRunner timeout keys are explicitly seconds; retain raw evidence below.
     const formattedValue = path?.endsWith('_ms') && ['connecttimeout', 'receivetimeout', 'stepdownloadtimeout', 'keepalivetimeout', 'pagedownloadtimeout'].includes(key.toLowerCase()) && /^\d+(\.\d+)?$/.test(value) ? `${Number(value) * 1000} ms` : displayed
     if (disposition.status === 'non_applicable' && entry.status !== 'non_applicable') {
      const promotedSuffix = promotedDormantDraftSuffix(script, path, key)
      if (promotedSuffix) {
       dormantSource.push(`${formattedSource} — dormant in source, ${promotedSuffix}`)
       dormantValues.push(formattedValue)
       dormantCoveredKeys.push(sourceIdentity)
      }
      continue
     }
     source.push(formattedSource)
     values.push(formattedValue)
     matchedSourceKeys.push(sourceIdentity)
     covered.add(sourceIdentity)
    }
   }
   if (!source.length && dormantSource.length > 0) {
    source.push(...dormantSource)
    values.push(...dormantValues)
    matchedSourceKeys.push(...dormantCoveredKeys)
    for (const coveredKey of dormantCoveredKeys) covered.add(coveredKey)
   }
   if (!source.length && path) continue
   const existing = path && groups[group].find(row => row.path === path)
   if (existing) {
    // Several source concepts can map to one destination. Deduplicate the
    // setting control without dropping any of their immutable source evidence.
    existing.imported = [...new Set([...existing.imported.split('\n'), ...source])].join('\n') || 'Source evidence not supplied by this importer'
    existing.importedSummary = [...new Set([existing.importedSummary, ...values])].filter(Boolean).join(' · ')
    existing.sourceKeys = [...new Set([...(existing.sourceKeys || []), ...matchedSourceKeys])]
    if (entry.notes && !existing.note.includes(entry.notes)) existing.note += `\n${entry.notes}`
    continue
   }
   const rowCategory = field?.category || (entry.area === 'Proxy' ? 'HTTP' : entry.area)
   const canonicalGroup = field?.group || resolveCanonicalRuntimeGroup(rowCategory, path)
   const subgroup = field?.subgroup || resolveRuntimeSubgroup(path, rowCategory)
   groups[group].push({
    id: `${entry.id}:${path || ''}`,
    path,
    category: rowCategory,
    group: canonicalGroup,
    subgroup,
    label: field?.label || path?.replace(/^config\./, '').replace(/_/g, ' ') || entry.concept,
    importedSummary: [...new Set(values)].join(' · '),
    imported: source.join('\n') || 'Source evidence not supplied by this importer',
    sourceKeys: [...new Set(matchedSourceKeys)],
    note: entry.notes || parityFallbackNote(group, entry.concept, path, field?.label),
    field: group === statuses[2] || group === statuses[3] ? undefined : field,
   })
  }
 }
 const profileKnown = Object.keys(dispositions).length > 0
 for (const [file, sections] of Object.entries(sourceFiles)) for (const [section, keys] of Object.entries(sections)) for (const [key, value] of Object.entries(keys)) {
  if (covered.has(`${file}/${section}/${key}`)) continue
  const disposition = dispositions[file]?.[section]?.[key]
  const parityEntry = parity.find(entry => entry.id === disposition?.parity_id)
  const group = dispositions[file] ? groupForStatus(parityEntry && disposition?.status === 'mapped' ? parityEntry.status : disposition?.status || '') : PROFILE_NOT_SELECTED_GROUP
  const canonicalGroup = resolveCanonicalRuntimeGroup(section)
  groups[group].push({
   id: `${file}/${section}/${key}`,
   category: section,
   group: canonicalGroup,
   subgroup: section,
   label: key,
   importedSummary: value || '(empty)',
   imported: `${value === '' ? '(empty)' : value} (${file})`,
   sourceKeys: [`${file}/${section}/${key}`],
   note: [formatRuntimeDispositionReason(disposition?.reason), disposition?.note || sourceFallbackNote(file, section, key, group, profileKnown)].filter(Boolean).join(' — '),
  })
 }
 const kafka = metadata?.preserved?.java_kafka_settings as {
  settings?: Array<{ name: string; value: string; source_file: string; start_line?: number; go_support: string; go_fields?: string[]; notes?: string }>
  native_migration_blockers?: string[]
 } | undefined
 for (const [index, setting] of (kafka?.settings || []).entries()) {
  const group = setting.go_support === 'non_applicable' ? 'Not applicable' : ['partial', 'unsupported', 'unresolved', 'requires_binding'].includes(setting.go_support) ? 'Requires decision' : 'Preserved only'
  groups[group].push({
   id: `java-kafka:${index}:${setting.name}`,
   category: 'Kafka producer (Java source)',
   group: 'Protocol behavior & session',
   subgroup: 'Kafka producer (Java source)',
   label: setting.name,
   importedSummary: setting.value,
   imported: `${setting.value} (${setting.source_file}${setting.start_line ? `:${setting.start_line}` : ''})`,
   sourceKeys: [`java-kafka:${index}:${setting.name}`],
   note: [`Go support: ${setting.go_support.replace(/_/g, ' ')}.`, setting.go_fields?.length ? `Equivalent Go fields: ${setting.go_fields.join(', ')}.` : '', setting.notes,
    'The imported draft retains its Java lifecycle. These are migration references; they are not applied to a native Go Kafka script.', ...(kafka?.native_migration_blockers || [])].filter(Boolean).join(' '),
  })
 }
 // Importers without parity show actual settings across all 7 canonical groups, never invented mapping evidence.
 const known = new Set(Object.values(groups).flat().map(r => r.path).filter(Boolean))
 const isHttpFamily = HTTP_FAMILY_PROTOCOLS.includes(script.protocol)
 const defaults = [
  'Target & identity',
  'Run logic',
  'Pacing',
  'Think time',
  'Error handling',
  'Logging',
  'Diagnostics',
  // A browser script lists the shared HTTP rows it honors (settingIsRelevant
  // keeps only the catalog's browser rows of these categories).
  ...(isHttpFamily || script.protocol === 'browser' ? ['HTTP', 'Browser emulation'] : []),
  ...(script.protocol === 'soap' ? ['SOAP'] : []),
  ...(script.protocol === 'browser' ? ['Browser'] : []),
  ...(webSocketSettingsApply(script) ? ['WebSocket'] : []),
  ...(script.protocol === 'kafka' ? ['Kafka'] : []),
  ...(script.protocol?.startsWith('jms') ? ['JMS'] : []),
  ...(PROTOCOL_CATEGORIES[script.protocol] ? [PROTOCOL_CATEGORIES[script.protocol]] : []),
 ]
 const current = activeFields.filter(f => {
  if (known.has(f.path)) return false
  const isConfigured = readSetting(script, f.path) !== undefined
  // A review-only setting has nothing to show until the draft holds a value.
  if (f.readOnly && !isConfigured) return false
  return (isConfigured || defaults.includes(f.category)) && settingIsRelevant(script, f.path, isConfigured)
 })
 groups['Additional APEX settings'] = current.map(f => ({
  id: f.path,
  category: f.category,
  group: f.group,
  subgroup: f.subgroup,
  label: f.label,
  path: f.path,
  imported: 'No source mapping reported',
  note: f.readOnly ? `${draftRuntimeSettingNote(f.path, f.label)} Listed for review only: edit it in Author after import.` : draftRuntimeSettingNote(f.path, f.label),
  field: f,
 }))
 const soapScript = protocolsAreAllSoap([script.protocol])
 for (const rows of Object.values(groups)) for (const row of rows) {
  const override = row.path ? browserEmulationOverrideNote(script, row.path) : undefined
  if (override) row.note = `${row.note}\n${override}`
  // SOAP requests are POST XML: GET/HTML cache and resource settings do not act on them.
  const soapInactive = soapScript && row.path ? soapInactiveNote(row.path) : undefined
  if (soapInactive) row.note = `${row.note}\n${soapInactive}.`
 }
 return groups
}

const formatOverrideValue = (value: unknown) => typeof value === 'boolean' ? (value ? 'Enabled' : 'Disabled') : String(value)

/**
 * The engine applies browser emulation after the HTTP settings
 * (pkg/engine/config_protocols.go appendBrowserEmulationHTTPConfig), so these
 * draft values replace config.http.* at replay. Say so on the overridden row.
 */
export function browserEmulationOverrideNote(script: ScriptDefinition, path: string): string | undefined {
 const emulation = script.config?.browser_emulation
 if (!emulation) return undefined
 if (path === 'config.http.cache_enabled' && emulation.cache?.simulate_cache != null) {
  return `Replay uses the browser emulation "Simulate browser cache" value (${formatOverrideValue(emulation.cache.simulate_cache)}) instead of this setting.`
 }
 const mode = String(emulation.mode || '').trim().toLowerCase()
 if (path === 'config.http.user_agent' && ((mode === 'custom' && String(emulation.custom_user_agent || '').trim()) || mode === 'specific')) {
  return mode === 'custom'
   ? 'Replay sends the browser emulation custom User-Agent instead of this header.'
   : 'Replay sends the User-Agent of the emulated browser instead of this header.'
 }
 if (path === 'config.http.accept_language' && String(emulation.language || '').trim()) {
  return `Replay sends the Accept-Language for the browser emulation language (${emulation.language}) instead of this header.`
 }
 return undefined
}

// The runtime category of each protocol family's own settings section.
const PROTOCOL_CATEGORIES: Record<string, string> = {
 kafka: 'Kafka',
 eventhubs: 'Event Hubs',
 grpc: 'gRPC',
 websocket: 'WebSocket',
 database: 'Database',
 network: 'Network',
 appium: 'Appium',
 java_http: 'Java HTTP',
 java_vuser: 'Java VUser',
 sap_gui: 'SAP GUI',
 browser: 'Browser',
}


// Protocol-specific sections an unconfigured setting is offered for. A
// configured value is always shown, whatever the protocol.
const PROTOCOL_SECTION_PREFIXES: Array<[string, (protocol: string, script: ScriptDefinition) => boolean]> = [
 ['config.browser.', protocol => protocol === 'browser'],
 ['config.websocket.', (_protocol, script) => webSocketSettingsApply(script)],
 ['config.results.message_detail.', protocol => isExchangeCaptureApplicable(protocol)],
 ['config.kafka.', protocol => protocol === 'kafka'],
 ['config.jms.', protocol => protocol.startsWith('jms')],
 ['config.eventhubs.', protocol => protocol === 'eventhubs'],
 ['config.grpc.', protocol => protocol === 'grpc'],
 ['config.database.', protocol => protocol === 'database'],
 ['config.network.', protocol => protocol === 'network'],
 ['config.appium.', protocol => protocol === 'appium'],
 ['config.java_http.', protocol => protocol === 'java_http'],
 ['config.java_vuser.', protocol => protocol === 'java_vuser'],
 ['config.sapgui.', protocol => protocol === 'sap_gui'],
 ['config.observability.trace_carrier', protocol => protocol === 'kafka' || protocol === 'eventhubs' || protocol.startsWith('jms')],
]

/**
 * Run-logic fields kept from the source that do not drive execution: the
 * engine orders iterations from run_logic.blocks. Only Java VUser scripts act
 * on them (a non-sequential schedule or a sequence turns off shared-JVM
 * pooling), so they stay editable there and read-only elsewhere.
 */
export const IMPORT_PRESERVED_RUN_LOGIC_PATHS: ReadonlySet<string> = new Set([
 'config.run_logic.block_scheduling',
 'config.run_logic.action_sequence',
])

export function importSettingIsPreservedOnly(script: ScriptDefinition, path: string): boolean {
 return IMPORT_PRESERVED_RUN_LOGIC_PATHS.has(path) && (script.protocol || '').trim().toLowerCase() !== 'java_vuser'
}

/**
 * The options a setting offers for this script: exchange capture's sampled and
 * adaptive modes run for HTTP-family scripts only, so other protocols get off
 * and errors (a configured value stays listed so the review shows it).
 */
export function settingOptionsForScript(script: ScriptDefinition, path: string, options?: readonly string[]): string[] | undefined {
 if (!options) return undefined
 if (path !== 'config.results.message_detail.mode' || isExchangeCaptureApplicable(script.protocol)) return [...options]
 const configured = String(readSetting(script, path) ?? '').trim().toLowerCase()
 return options.filter(option => option === 'off' || option === 'errors' || option === configured)
}

function browserSessionIdentityCount(script: ScriptDefinition): number {
 const identities = readSetting(script, 'config.browser.session.identities')
 return Array.isArray(identities) ? identities.length : 0
}

export function settingIsRelevant(script: ScriptDefinition, path: string, isConfigured = false): boolean {
 const protocol = (script.protocol || '').trim().toLowerCase()
 if (path.startsWith('config.soap.') && protocol !== 'soap') return false
 // The browser adapter also honors http_errors_as_warnings (a page load
 // answered with an error status proceeds), so it is offered there too.
 if (path === 'config.http.http_errors_as_warnings' && protocol === 'browser') return true
 const nativeReplayPolicies = ['http_errors_as_warnings', 'fail_noncritical_resources', 'resource_timeout_as_warning', 'legacy_html_checks', 'dns_cache', 'challenge_delay_ms']
 if (nativeReplayPolicies.some(key => path === `config.http.${key}`) && !['http', 'http/1.1', 'http/2', 'http/3', 'soap', 'java_http'].includes(protocol)) return false
 if (!isConfigured) {
  // A browser script reads only the shared rows the catalog lists for it (HTTP
  // errors as warnings, the new-user cache pair, download filters and network
  // simulation); its proxy, TLS, credentials and timeouts are config.browser's.
  const browserSharedRow = protocol === 'browser' && catalogFieldAppliesTo(path, 'browser') === true
  if ((path.startsWith('config.http.') || path.startsWith('config.browser_emulation.') || path.startsWith('config.web_runtime.')) && !HTTP_FAMILY_PROTOCOLS.includes(protocol) && !browserSharedRow) return false
  const section = PROTOCOL_SECTION_PREFIXES.find(([prefix]) => path.startsWith(prefix))
  if (section && !section[1](protocol, script)) return false
  // The catalog names the protocols a setting applies to.
  if (protocol && catalogFieldAppliesTo(path, protocol) === false) return false
  // Any session setting needs 1 or more identities (pkg/dsl/browser_session.go),
  // which the review lists but does not edit, so without them it is a dead end.
  if (path.startsWith('config.browser.session.') && path !== 'config.browser.session.identities' && !browserSessionIdentityCount(script)) return false
 }
 // Runtime spellings: stored "TPS" is tps pacing, "Normal" is gaussian think time,
 // " Gamma " is the gamma arrival process (as Author and the engine read it).
 const think = canonicalThinkTimeType(script.config?.think_time?.type) || 'fixed'
 const pacing = canonicalPacingType(script.config?.pacing?.type)
 const pacingModes: Record<string, string[]> = { delay_ms: ['fixed_delay'], interval_ms: ['fixed_interval'], min_delay_ms: ['random_delay'], max_delay_ms: ['random_delay'], min_interval_ms: ['random_interval'], max_interval_ms: ['random_interval'], tps: ['tps'] }
 if (path.startsWith('config.pacing.quota.')) return isConfigured || pacing === 'quota'
 if (path === 'config.pacing.arrival_process') return isConfigured || pacing === 'tps'
 if (path === 'config.pacing.burstiness') return isConfigured || (pacing === 'tps' && String(readSetting(script, 'config.pacing.arrival_process') ?? '').trim().toLowerCase() === 'gamma')
 if (path.startsWith('config.pacing.')) return !pacingModes[path.split('.').pop()!] || pacingModes[path.split('.').pop()!].includes(pacing)
 if (path === 'config.think_time.min_percent' || path === 'config.think_time.max_percent') return think === 'random_percentage'
 if (path === 'config.think_time.mean_ms') return ['fixed', 'gaussian', 'normal', 'exponential'].includes(think)
 if (path === 'config.think_time.std_ms') return ['gaussian', 'normal'].includes(think)
 if (path === 'config.think_time.min_ms' || path === 'config.think_time.max_ms') return ['random', 'uniform', 'gaussian', 'normal'].includes(think)
 return true
}
