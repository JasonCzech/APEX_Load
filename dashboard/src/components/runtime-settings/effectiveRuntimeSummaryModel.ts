import type { PartialRuntimeSettingsOverride, RuntimeSettingsOverride } from '../../types/runtimeSettings'
import type { ScriptConfig } from '../../types/scripts'
import type { ContinueOnErrorResolution } from '../../types/testConfiguration'
import type { RuntimeProtocolOverrideSections, RuntimeProtocolSectionKey } from '../../types/runtimeSettings'
import { isSensitiveCredentialPreviewHeader } from '../credentialPreviewPolicy'
import { formatHTTPVersion } from '../httpVersionModel'
import {
  JAVA_VUSER_OVERRIDE_FIELDS,
  RUNTIME_OVERRIDE_SCHEMA,
  RUNTIME_PROTOCOL_OVERRIDE_SECTIONS,
  effectiveRuntimeValue,
  prepareRuntimeRows,
  resolveRuntimeOverrideFields,
  resolveRuntimeRowsValue,
  type PreparedRuntimeRows,
} from '../runtimeSettingsModel'
import {
  CANONICAL_RUNTIME_GROUPS,
  getCanonicalGroupForPath,
  type CanonicalRuntimeGroupId,
  type RuntimeValueProvenance,
} from './canonicalRuntimeTaxonomy'
import {
  isCredentialShapedValue,
  protocolCredentialLeaves,
  protocolLeafSecretBearing,
  secretNameFieldIssue,
  type ProtocolCredentialLeaf,
} from './protocolCredentialLeaves'
import { PROTOCOL_OVERRIDE_OPTION_LABELS, runtimeFieldLabelWithUnit } from './protocolOverrideFieldSpecs'
import { RUNTIME_CATALOG_FIELDS } from './runtimeCatalogFieldMirror'
import {
  AUTH_TYPE_OPTIONS,
  IP_VERSION_OPTIONS,
  LOG_LEVEL_OPTIONS,
  PROXY_MODE_OPTIONS,
  SCENARIO_OVERRIDE_SELECT_OPTIONS,
  type OverrideOption,
} from './scenarioOverrideOptions'
import { REDACTED_SECRET, formatOverrideValue } from './scenarioOverrideValues'

// The read-only "effective runtime settings" summary shared by the queued
// scenario preview, the test manifest, the run report and the archive. It
// resolves every path through the stored override rows exactly as execution
// applies them (resolveRuntimeRowsValue: group row over the scenario/run row; a
// partial row supplies only the paths override_fields lists, a v1 row supplies
// every section it carries whole), then the script's own value when the
// surface knows the script. Values arrive masked by the API (maskRuntimeSettings),
// and that mask is the control. This view adds a best-effort backstop on top: the
// "[REDACTED]" mask reads as a stored secret, a {{secret.NAME}} reference reads as a
// reference, the catalogued native protocol credential leaves are classified as
// Apply to groups classifies them (protocolCredentialLeaves), and any other leaf or
// key named like a credential is not echoed.

/** A stored override row as the API returns it (masked), v1 or partial. */
export type StoredRuntimeRow = RuntimeSettingsOverride | PartialRuntimeSettingsOverride | null | undefined

export interface EffectiveRuntimeGroupSource {
  /** Group name, shown as the block heading. */
  name: string
  protocol?: string
  /** The group's own stored override row. */
  row?: StoredRuntimeRow
  /**
   * The group's effective iteration count (TestGroup.iterations): the root and group rows merged
   * with the compact groups[].iterations, or the script cap an iteration-terminated run keeps.
   * It is a resolved value, not a layer, so it never decides provenance on its own.
   */
  iterations?: number
  /** The compact groups[].iterations the group itself set (TestGroup.iteration_override). */
  iterationOverride?: number
  /** Whether iterationOverride is authoritative (absent on rows stored before it existed). */
  iterationOverrideKnown?: boolean
  /** How the API resolved continue-on-error for this group, when it reports it. */
  continueOnError?: ContinueOnErrorResolution
  /**
   * The schedule's termination mode, when the surface knows it (the queued preview). A duration
   * schedule removes a closed-model script's per-VUser iteration cap at launch.
   */
  scheduleTerminationMode?: string
  /** The script's config, when the surface has it (the queued preview's library reference). */
  scriptConfig?: ScriptConfig
}

export type EffectiveRuntimeValueKind =
  | 'value'
  /** A layer supplies the path with no value: the engine default applies. */
  | 'cleared'
  /** The API's "[REDACTED]" mask, or a controller-owned runtime secret reference. */
  | 'stored_secret'
  /** A credential leaf that carries a value; never echoed. */
  | 'hidden'
  /** A {{secret.NAME}} project-secret reference. */
  | 'secret_reference'
  /** A section a layer replaces whole (v1 rows, or a partial row listing the section). */
  | 'section'

export interface EffectiveRuntimeEntry {
  path: string
  label: string
  kind: EffectiveRuntimeValueKind
  /** Display text; never a raw secret value. */
  text: string
  /** The referenced secret's name, for kind secret_reference. */
  secretName?: string
  /** The layer that supplies the value; absent when only the resolved value is known (legacy rows). */
  provenance?: RuntimeValueProvenance
}

export type EffectiveRuntimeCategoryId = CanonicalRuntimeGroupId | 'other'

export interface EffectiveRuntimeCategory {
  id: EffectiveRuntimeCategoryId
  label: string
  entries: EffectiveRuntimeEntry[]
}

export interface EffectiveRuntimeSummary {
  categories: EffectiveRuntimeCategory[]
  /** Entries an override layer (group or scenario) supplies. */
  overrideCount: number
  /** Whether script values were known when the summary was resolved. */
  scriptKnown: boolean
}

const OTHER_CATEGORY_LABEL = 'Other runtime settings'

/** Paths a summary shows from the script when the surface knows the script and no override covers them. */
export const SCRIPT_KEY_PATHS = [
  'base_url',
  'http.version',
  'http.request_timeout_ms',
  'http.connect_timeout_ms',
  'http.tls.min_version',
  'http.tls.max_version',
  'soap.version',
  'soap.fault_handling.fail_on_fault',
  'soap.ws_security.username_token.password_type',
  'run_logic.iterations',
  'think_time.type',
  'pacing.type',
  'error_handling.continue_on_error',
  'log.level',
] as const

const FIELD_LABELS: Readonly<Record<string, string>> = {
  base_url: 'Base URL',
  'http.version': 'HTTP version',
  'http.request_timeout_ms': 'Request timeout (ms)',
  'http.connect_timeout_ms': 'Connect timeout (ms)',
  'http.tls': 'TLS settings',
  'http.tls.min_version': 'TLS min version',
  'http.tls.max_version': 'TLS max version',
  soap: 'SOAP settings',
  'soap.version': 'SOAP version',
  'soap.fault_handling.fail_on_fault': 'Fail on SOAP fault',
  'soap.ws_security': 'WS-Security',
  'soap.ws_security.username_token.username': 'WS-Security username',
  'soap.ws_security.username_token.password': 'WS-Security password',
  'soap.ws_security.username_token.password_type': 'WS-Security password type',
  'soap.ws_security.username_token.nonce': 'WS-Security nonce',
  'soap.ws_security.username_token.created': 'WS-Security created timestamp',
  'soap.ws_security.timestamp.ttl_seconds': 'WS-Security timestamp TTL (seconds)',
  'run_logic.iterations': 'Iterations',
  'log.level': 'Log level',
  // Every field the debugger's session overrides editor offers has a name here, so the
  // debugger and the read-only views (preview, manifest, run report, archive) agree.
  'http.user_agent': 'User agent',
  'think_time.type': 'Think time type',
  'think_time.mean_ms': 'Think time mean (ms)',
  'think_time.min_ms': 'Think time min (ms)',
  'think_time.max_ms': 'Think time max (ms)',
  'think_time.multiplier': 'Think time multiplier',
  'think_time.limit_ms': 'Think time limit (ms)',
  'http.tls_timeout_ms': 'TLS handshake timeout (ms)',
  'http.idle_timeout_ms': 'Idle timeout (ms)',
  'http.max_conns_per_host': 'Max connections per host',
  'http.keep_alive': 'Keep-alive',
  'http.tls.insecure_skip_verify': 'Skip TLS verification',
  'http.proxy_mode': 'Proxy mode',
  'http.proxy.url': 'Proxy URL',
  'http.proxy.pac_url': 'PAC URL',
  'http.proxy.username': 'Proxy username',
  'http.proxy.password': 'Proxy password',
  'http.auth.type': 'Auth type',
  'http.auth.username': 'Auth username',
  'http.auth.password': 'Auth password',
  'http.auth.token': 'Auth token',
  'http.auth.domain': 'Auth domain',
  'http.max_redirects': 'Max redirects',
  'http.cookies_enabled': 'Cookies',
  'error_handling.max_retries': 'Max retries',
  'error_handling.retry_delay_ms': 'Retry delay (ms)',
  'error_handling.retry_backoff': 'Retry backoff',
  'error_handling.snapshot_on_error': 'Snapshot on error',
  'log.on_error_only': 'Extended log only on errors',
  'log.max_response_bytes': 'Max logged response (bytes)',
  // The group editor's own names for the paths it edits, so the read-only views match it.
  'error_handling.continue_on_error': 'Continue on error',
  'error_handling.fail_transaction_on_error_message': 'Fail transaction on error message',
  'error_handling.honor_retry_after': 'Honor Retry-After',
  'error_handling.retry_after_max_ms': 'Retry-After cap (ms)',
  'error_handling.retry_on': 'Retry on',
  'pacing.type': 'Pacing',
  'pacing.arrival_process': 'Arrival process',
  'pacing.burstiness': 'Burstiness',
  'pacing.delay_ms': 'Pacing delay (ms)',
  'pacing.interval_ms': 'Pacing interval (ms)',
  'pacing.min_delay_ms': 'Min pacing delay (ms)',
  'pacing.max_delay_ms': 'Max pacing delay (ms)',
  'pacing.min_interval_ms': 'Min pacing interval (ms)',
  'pacing.max_interval_ms': 'Max pacing interval (ms)',
  'pacing.quota.adaptive_aimd': 'Adaptive AIMD throttling',
  'pacing.rate_stages': 'Rate stages',
  'pacing.seed': 'Arrival seed',
  'pacing.tps': 'Target TPS',
  'run_logic.action_sequence': 'Action sequence',
  'run_logic.auto_transactions': 'Auto-transactions',
  'run_logic.block_scheduling': 'Block scheduling',
  'run_logic.blocks': 'Run logic blocks',
  'run_logic.global_iterations': 'Global iterations',
  'run_logic.max_in_flight': 'Maximum in-flight iterations',
  'run_logic.max_transactions': 'Max transactions',
  'run_logic.termination_mode': 'Termination mode',
  'run_logic.workload_model': 'Workload model',
  'think_time.distribution': 'Think time distribution',
  'think_time.std_ms': 'Think time std dev (ms)',
  'think_time.min_percent': 'Think time min percent',
  'think_time.max_percent': 'Think time max percent',
  'http.auth.hosts': 'Send credentials only to hosts',
  'http.cache_enabled': 'HTTP cache',
  'http.clear_cookies_per_iteration': 'Clear learned cookies each iteration',
  'http.max_idle_conns': 'Max idle connections',
  'http.proxy.no_proxy': 'No-proxy hosts',
  'http.tls.ca_cert_file': 'CA cert file',
  'http.tls.client_cert_file': 'Client cert file',
  'http.tls.client_key_file': 'Client key file',
  'http.traceparent': 'Trace context',
  'http.traceparent_sampled': 'Trace sampling',
  'browser.capture_screenshots': 'Capture screenshots',
  'browser.device_profile': 'Device profile',
  'browser.download_resources': 'Download resources',
  'browser.engine': 'Browser engine',
  'browser.headless': 'Headless',
  'browser.orientation': 'Orientation',
  'browser.quic': 'HTTP/3 (QUIC)',
  'browser.slow_mo_ms': 'Slow-mo (ms)',
  'browser.system_language': 'Emulated system language',
  'browser.touch_mode': 'Touch mode',
  'browser.user_agent': 'Browser user agent',
  'browser.viewport.height': 'Viewport height',
  'browser.viewport.width': 'Viewport width',
  'browser_emulation.browser_type': 'Browser type',
  'browser_emulation.browser_version': 'Browser version',
  'browser_emulation.cache.clear_cache_for_new_user': 'Clear cache for a new user',
  'browser_emulation.custom_user_agent': 'Custom User-Agent',
  'browser_emulation.language': 'Browser language',
  'browser_emulation.mode': 'Browser emulation mode',
  'browser_emulation.platform': 'Browser platform',
  'think_time.ignore': 'Ignore think time',
  'log.redact_run_evidence': 'Redact script credentials in run evidence',
  'log.error_buffer_bytes': 'Error history buffer (bytes)',
  'log.extended_options': 'Extended log options',
  'pacing.quota.tpm': 'Tokens per minute (TPM)',
  'pacing.quota.rpm': 'Requests per minute (RPM)',
  'pacing.quota.estimated_tokens_per_request': 'Estimated tokens per request',
  'pacing.quota.burst_tokens': 'Burst tokens',
  'pacing.quota.default_tokens': 'Default tokens',
  'pacing.quota.headroom_ratio': 'Headroom ratio',
  'http.ip_version': 'IP family',
}

const LABEL_WORDS: Readonly<Record<string, string>> = {
  http: 'HTTP', https: 'HTTPS', tls: 'TLS', soap: 'SOAP', url: 'URL', urls: 'URLs', ws: 'WS', ms: '(ms)',
  ip: 'IP', ips: 'IPs', jdk: 'JDK', jvm: 'JVM', vm: 'VM', dns: 'DNS', html: 'HTML', quic: 'QUIC', pac: 'PAC',
  ca: 'CA', id: 'ID', tps: 'TPS', tpm: 'TPM', rpm: 'RPM', ttl: 'TTL', mime: 'MIME', vusers: 'VUsers', csv: 'CSV',
  har: 'HAR', jwt: 'JWT', aimd: 'AIMD', ept: 'EPT', xbootclasspath: 'Xbootclasspath',
  jms: 'JMS', grpc: 'gRPC', eventhubs: 'Event Hubs', websocket: 'WebSocket', sasl: 'SASL', oauth: 'OAuth', dsn: 'DSN',
  ssl: 'SSL', jmeter: 'JMeter', llm: 'LLM', kafka: 'Kafka', aad: 'AAD',
}

const SECTION_WORDS: Readonly<Record<string, string>> = {
  env: 'Environment variable',
  java_vuser: 'Java',
  java_http: 'Java over HTTP',
  browser: 'Browser',
  web_runtime: 'Web runtime',
}

function humanize(segment: string): string[] {
  return segment.split('_').filter(Boolean).map(word => LABEL_WORDS[word.toLowerCase()] ?? word.toLowerCase())
}

/** The longest prefix of `path` that is a map (headers, properties, metadata), or undefined. */
function mapPrefix(path: string): string | undefined {
  const segments = path.split('.')
  for (let index = segments.length - 1; index >= 1; index--) {
    const prefix = segments.slice(0, index).join('.')
    if (mapKind(prefix)) return prefix
  }
  return undefined
}

/** Whether a path has a curated name rather than one built from its segments. */
export function hasCuratedRuntimeFieldLabel(path: string): boolean {
  return Object.prototype.hasOwnProperty.call(FIELD_LABELS, path)
}

/** A sentence-case label for a canonical override path. */
export function effectiveRuntimeFieldLabel(path: string): string {
  const known = FIELD_LABELS[path]
  if (known) return known
  const [root, ...rest] = path.split('.')
  if (root === 'env' && rest.length > 0) return `Environment variable ${rest.join('.')}`
  // The catalog's name (the one the protocol tabs and Author show), with its unit.
  const catalog = RUNTIME_CATALOG_FIELDS[path]
  if (catalog) return runtimeFieldLabelWithUnit(path, catalog[0])
  // A map key (a header name, a client property such as max.request.size) is kept verbatim, whole.
  const map = mapPrefix(path)
  if (map) return `${effectiveRuntimeFieldLabel(map)} ${path.slice(map.length + 1)}`
  const rootWord = SECTION_WORDS[root] ?? LABEL_WORDS[root.toLowerCase()]
  const words = [...(rootWord ? [rootWord] : humanize(root)), ...rest.flatMap(segment => humanize(segment))]
  const text = words.join(' ')
  // A table word keeps its own case (gRPC); a humanized word starts the sentence.
  return rootWord ? text : text.charAt(0).toUpperCase() + text.slice(1)
}

// ---------------------------------------------------------------------------
// Path shapes, from the generated override schema.

type PathKind = { kind: 'struct'; fields: readonly string[] } | { kind: 'map' } | { kind: 'leaf' }

const structFieldCache = new Map<string, Map<string, string>>()

function structFields(name: string): Map<string, string> {
  const cached = structFieldCache.get(name)
  if (cached) return cached
  const fields = new Map<string, string>()
  for (const entry of (RUNTIME_OVERRIDE_SCHEMA[name] ?? '').split(' ')) {
    if (!entry) continue
    const [field, kind = ''] = entry.split(':')
    fields.set(field, kind)
  }
  structFieldCache.set(name, fields)
  return fields
}

function pathKind(path: string): PathKind {
  if (path === 'env') return { kind: 'map' }
  if (path === 'java_vuser') return { kind: 'struct', fields: JAVA_VUSER_OVERRIDE_FIELDS }
  if (path.startsWith('env.') || path.startsWith('java_vuser.') || path === 'redaction_rules') return { kind: 'leaf' }
  let struct = 'ScriptConfig'
  const segments = path.split('.')
  for (let index = 0; index < segments.length; index++) {
    const kind = structFields(struct).get(segments[index])
    if (kind === undefined || kind === '') return { kind: 'leaf' }
    if (kind === '*') return index === segments.length - 1 ? { kind: 'map' } : { kind: 'leaf' }
    if (index === segments.length - 1) return { kind: 'struct', fields: [...structFields(kind).keys()] }
    struct = kind
  }
  return { kind: 'leaf' }
}

function mapKind(path: string): boolean {
  return pathKind(path).kind === 'map'
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

function hasDisplayValue(value: unknown): boolean {
  if (value === undefined || value === null || value === '') return false
  if (Array.isArray(value)) return value.length > 0
  if (isPlainObject(value)) return Object.keys(value).length > 0
  return true
}

/**
 * The leaf paths a value at `path` carries: a struct walks its set fields, a
 * map lists its keys, anything else is one leaf. Nested structs with nothing
 * set drop out; the top path is kept when it carries nothing (an empty
 * section a v1 row applies whole).
 */
function leafPaths(path: string, value: unknown, top = true): string[] {
  return leafEntries(path, value, top).map(([leaf]) => leaf)
}

/** leafPaths with each leaf's value (a map key may hold dots, so values are not re-read by path). */
function leafEntries(path: string, value: unknown, top = true): Array<[string, unknown]> {
  const shape = pathKind(path)
  if (shape.kind === 'leaf') return top || hasDisplayValue(value) ? [[path, value]] : []
  const children: Array<[string, unknown]> = []
  if (isPlainObject(value)) {
    const keys = shape.kind === 'struct' ? shape.fields.filter(field => Object.prototype.hasOwnProperty.call(value, field)) : Object.keys(value)
    for (const key of keys) {
      const child = `${path}.${key}`
      if (shape.kind === 'map') {
        children.push([child, value[key]])
        continue
      }
      children.push(...leafEntries(child, value[key], false))
    }
  }
  if (children.length > 0) return children
  return top ? [[path, value]] : []
}

// ---------------------------------------------------------------------------
// Value display.

const SECRET_REFERENCE = /^\{\{\s*secret\.\s*([A-Za-z0-9_.-]{1,249})\s*\}\}$/
/** Controller-owned references the server writes in place of a typed credential (pkg/api runtimeOverrideSecretPrefix). */
const RUNTIME_SECRET_PREFIX = 'APEX_RUNTIME_OVERRIDE_'
const CREDENTIAL_LEAF = /(password|passphrase|secret|token|api[_-]?key|authorization|credential|private[_-]?key|cookie)/i
/** A leaf that holds a credential; a leaf naming its kind (password_type) does not. */
function credentialLeaf(name: string): boolean {
  return CREDENTIAL_LEAF.test(name) && !/_(type|mode)$/i.test(name)
}
const MASK_TOKENS = [REDACTED_SECRET, '%5BREDACTED%5D', '%5bREDACTED%5d']

function containsMask(text: string): boolean {
  return MASK_TOKENS.some(token => text.includes(token))
}

function withoutMasks(text: string): string {
  return MASK_TOKENS.reduce((current, token) => current.split(token).join('***'), text)
}

/** Option labels the editors show for paths outside the scenario select table. */
const READ_ONLY_OPTION_LABELS: Readonly<Record<string, readonly OverrideOption[]>> = {
  'http.proxy_mode': PROXY_MODE_OPTIONS,
  'http.auth.type': AUTH_TYPE_OPTIONS,
  'http.ip_version': IP_VERSION_OPTIONS,
  'log.level': LOG_LEVEL_OPTIONS,
}

/** The editor's name for a stored select value, or undefined when the path has no option table. */
function optionLabel(path: string, value: string): string | undefined {
  if (path === 'http.version') {
    const label = formatHTTPVersion(value)
    return label.startsWith('Unsupported') ? undefined : label
  }
  const protocol = PROTOCOL_OVERRIDE_OPTION_LABELS[`${path}:${value}`]
  if (protocol) return protocol
  const options = SCENARIO_OVERRIDE_SELECT_OPTIONS[`config.${path}`] ?? READ_ONLY_OPTION_LABELS[path]
  const wanted = value.trim().toLowerCase()
  return options?.find(option => option.value.toLowerCase() === wanted)?.label
}

const PROTOCOL_SECTIONS: ReadonlySet<string> = new Set(RUNTIME_PROTOCOL_OVERRIDE_SECTIONS)

/**
 * The catalogued native protocol credential leaf a string at `path` is
 * (protocolCredentialLeaves, the classifier Apply to groups and the plan check
 * use), or undefined for any other path.
 */
function protocolCredentialLeafAt(path: string, value: string): ProtocolCredentialLeaf | undefined {
  const section = path.slice(0, path.indexOf('.'))
  if (!PROTOCOL_SECTIONS.has(section)) return undefined
  const map = mapPrefix(path)
  const segments = map ? [...map.split('.'), path.slice(map.length + 1)] : path.split('.')
  const row: Record<string, unknown> = {}
  let node = row
  segments.forEach((segment, index) => {
    if (index === segments.length - 1) {
      // The broker list is the one list leaf; each broker is classified on its own.
      node[segment] = path === 'kafka.brokers' ? [value] : value
      return
    }
    const child: Record<string, unknown> = {}
    node[segment] = child
    node = child
  })
  return protocolCredentialLeaves(row as RuntimeProtocolOverrideSections, [section as RuntimeProtocolSectionKey])
    .find(leaf => leaf.fieldPath === path)
}

/** Whether a catalogued protocol leaf's value is credential material (never shown). */
function protocolLeafHidden(leaf: ProtocolCredentialLeaf): boolean {
  switch (leaf.kind) {
    case 'secret':
      return true
    case 'secret_name':
      // A secret NAME is shown; anything else in the field is read as the credential itself.
      return secretNameFieldIssue(leaf.value) !== undefined
    case 'identity':
      // Without the sibling credential the leaf is judged by its shape alone.
      return isCredentialShapedValue(leaf.value)
    default:
      return protocolLeafSecretBearing(leaf)
  }
}

/** Whether a string at `path` is withheld: a catalogued protocol credential, or a leaf or key named like one. */
function credentialValueHidden(path: string, value: string): boolean {
  const protocolLeaf = protocolCredentialLeafAt(path, value)
  if (protocolLeaf) {
    if (protocolLeafHidden(protocolLeaf)) return true
    // Only secret names and URLs are exempt from the name rule; a header or property
    // keyed like a credential (x-password, ssl.key.password) is still withheld.
    if (protocolLeaf.kind === 'secret_name' || protocolLeaf.kind === 'url') return false
    if (protocolLeaf.kind === 'header' || protocolLeaf.kind === 'free_text') {
      return credentialLeaf(protocolLeaf.key ?? path.slice(path.lastIndexOf('.') + 1))
    }
  }
  const leaf = path.slice(path.lastIndexOf('.') + 1)
  if (credentialLeaf(leaf)) return true
  if (path.startsWith('env.') && credentialLeaf(path.slice('env.'.length))) return true
  const map = mapPrefix(path)
  if (map === 'http.default_headers' && isSensitiveCredentialPreviewHeader(path.slice(map.length + 1))) return true
  return false
}

const HIDDEN_ITEM = '***'

/**
 * One item of a list, or one field of a structured value (a rate stage, a header list
 * row): masks and credentials read as ***. A field inside an object is also hidden when
 * its text is credential-shaped, since its key alone may not say what it holds.
 */
function describeNestedText(path: string, value: unknown, insideObject = false): string {
  if (insideObject && typeof value === 'string' && isCredentialShapedValue(value)) return HIDDEN_ITEM
  const described = describeValue(path, value)
  if (described.kind === 'secret_reference') return `{{secret.${described.secretName}}}`
  if (described.kind === 'hidden' || described.kind === 'stored_secret') return HIDDEN_ITEM
  return described.text
}

/** An object's fields, in its own order. A {name, value} row hides the value of a credential-named header or setting. */
function describeObjectFields(path: string, value: Record<string, unknown>): string {
  const name = typeof value.name === 'string' ? value.name : undefined
  const credentialNamed = name !== undefined && (credentialLeaf(name) || isSensitiveCredentialPreviewHeader(name))
  return Object.keys(value)
    .filter(key => hasDisplayValue(value[key]))
    .map(key => `${key}: ${credentialNamed && key === 'value' ? HIDDEN_ITEM : describeNestedText(`${path}.${key}`, value[key], true)}`)
    .join(', ')
}

function describeValue(path: string, value: unknown): Pick<EffectiveRuntimeEntry, 'kind' | 'text' | 'secretName'> {
  const leaf = path.slice(path.lastIndexOf('.') + 1)
  // A zero timeout is passed to no protocol (each applies its own only when > 0), so a
  // listed timeout with no value reads as the engine default, not as "0".
  if (!hasDisplayValue(value) || (value === 0 && /timeout/.test(leaf))) {
    return { kind: 'cleared', text: 'Not set (engine default applies)' }
  }
  if (typeof value === 'string') {
    const trimmed = value.trim()
    if (trimmed === REDACTED_SECRET) return { kind: 'stored_secret', text: 'Stored secret (hidden)' }
    const reference = SECRET_REFERENCE.exec(trimmed)
    if (reference) {
      return reference[1].toUpperCase().startsWith(RUNTIME_SECRET_PREFIX)
        ? { kind: 'stored_secret', text: 'Stored secret (hidden)' }
        : { kind: 'secret_reference', text: 'Secret reference', secretName: reference[1] }
    }
    if (credentialValueHidden(path, value)) return { kind: 'hidden', text: 'Set (hidden)' }
    // A masked URL or header keeps its shape; the masked parts read as ***.
    const shown = formatOverrideValue(value)
    if (containsMask(shown)) {
      return /^[a-z][a-z0-9+.-]*:\/\//i.test(trimmed)
        ? { kind: 'value', text: withoutMasks(shown) }
        : { kind: 'stored_secret', text: 'Stored secret (hidden)' }
    }
    return { kind: 'value', text: optionLabel(path, trimmed) ?? shown }
  }
  if (Array.isArray(value)) {
    if (credentialLeaf(leaf)) return { kind: 'hidden', text: 'Set (hidden)' }
    // Each list item reads as the field itself would (a broker, a retry condition, a rate stage).
    const items = value.map(item => (isPlainObject(item) ? describeObjectFields(path, item) : describeNestedText(path, item)))
    return { kind: 'value', text: items.join(value.some(isPlainObject) ? '; ' : ', ') }
  }
  if (isPlainObject(value)) return { kind: 'value', text: describeObjectFields(path, value) }
  return { kind: 'value', text: formatOverrideValue(value) }
}

/** One value as the read-only views show it: masks, references and credentials never read as values. */
export function formatEffectiveRuntimeValue(path: string, value: unknown): string {
  const described = describeValue(path, value)
  return described.kind === 'secret_reference' ? `${described.text} {{secret.${described.secretName}}}` : described.text
}

/**
 * A whole section (or one leaf) as one line of a summary row: each set leaf as
 * "label: value" in the read-only views' words, with masks, references and
 * credentials never echoed. A leaf path reads as its value alone. Null when the
 * value sets nothing.
 */
export function describeEffectiveRuntimeSection(path: string, value: unknown): string | null {
  if (pathKind(path).kind === 'leaf') return hasDisplayValue(value) ? formatEffectiveRuntimeValue(path, value) : null
  const leaves = leafEntries(path, value, false).filter(([, leafValue]) => hasDisplayValue(leafValue))
  if (leaves.length === 0) return null
  return leaves.map(([leaf, leafValue]) => `${effectiveRuntimeFieldLabel(leaf)}: ${formatEffectiveRuntimeValue(leaf, leafValue)}`).join(' · ')
}

// ---------------------------------------------------------------------------
// Resolution.

const LAYER_PROVENANCE: readonly RuntimeValueProvenance[] = ['group_override', 'scenario_default']

function rowFields(row: StoredRuntimeRow): string[] {
  return row ? resolveRuntimeOverrideFields(row as PartialRuntimeSettingsOverride) : []
}

/** The canonical group a whole section reads under (the taxonomy maps its fields, not the section). */
const SECTION_CATEGORIES: Readonly<Record<string, CanonicalRuntimeGroupId>> = {
  http: 'transport_connections',
  websocket: 'transport_connections',
  soap: 'protocol_behavior_session',
  web_runtime: 'protocol_behavior_session',
  browser_emulation: 'target_identity',
  run_logic: 'run_logic_pacing',
  pacing: 'run_logic_pacing',
  think_time: 'think_time',
  error_handling: 'errors_logging_diagnostics',
  log: 'errors_logging_diagnostics',
  results: 'errors_logging_diagnostics',
}

/** The catalog group of `path` or of its nearest catalogued ancestor (kafka.properties.KEY). */
function catalogGroupFor(path: string): CanonicalRuntimeGroupId | undefined {
  const segments = path.split('.')
  for (let length = segments.length; length >= 1; length--) {
    const group = RUNTIME_CATALOG_FIELDS[segments.slice(0, length).join('.')]?.[1]
    if (group) return group
  }
  return undefined
}

/**
 * The canonical group a path reads under: the offline taxonomy, then the catalog
 * group for the fields only the catalog places (native protocols, browser, Java),
 * then the group holding a nested struct's fields. Only paths neither knows (env
 * keys, redaction rules) read under "Other".
 */
export function effectiveRuntimeCategoryFor(path: string): EffectiveRuntimeCategoryId {
  const direct = getCanonicalGroupForPath(path) ?? catalogGroupFor(path) ?? SECTION_CATEGORIES[path]
  if (direct) return direct
  // A nested struct (http.quic, kafka.oauth) reads under the group that holds its fields.
  const holder = CANONICAL_RUNTIME_GROUPS.find(definition => definition.configPaths.some(field => field.startsWith(`${path}.`)))
  if (holder) return holder.id
  const catalogChild = Object.keys(RUNTIME_CATALOG_FIELDS).find(field => field.startsWith(`${path}.`) && RUNTIME_CATALOG_FIELDS[field][1])
  return catalogChild ? RUNTIME_CATALOG_FIELDS[catalogChild][1]! : 'other'
}

const ITERATIONS_PATH = 'run_logic.iterations'
const CONTINUE_ON_ERROR_PATH = 'error_handling.continue_on_error'

type ResolvedValue = { value: unknown; provenance?: RuntimeValueProvenance; text?: string }

/** The provenance of each continue-on-error source the API reports (continue_on_error_policy.go). */
const CONTINUE_ON_ERROR_PROVENANCE: Readonly<Record<string, RuntimeValueProvenance>> = {
  group: 'group_override',
  scenario: 'scenario_default',
  script: 'script',
  scenario_default: 'scenario_default',
}

/** Whether a row states continue-on-error: it supplies the path with a value (a section omitting it states nothing). */
function statedContinueOnError(row: PreparedRuntimeRows): boolean | undefined {
  const { index, value } = resolveRuntimeRowsValue(CONTINUE_ON_ERROR_PATH, row)
  return index === 0 && typeof value === 'boolean' ? value : undefined
}

/**
 * Continue-on-error as execution resolves it: the API's resolution when the source carries it,
 * otherwise the same layering (resolveGroupContinueOnError) — the group or scenario row only when
 * it states the value, then the script, then the scenario's enabled-by-default policy.
 */
function resolveContinueOnError(group: EffectiveRuntimeGroupSource, groupRow: PreparedRuntimeRows, scenarioRow: PreparedRuntimeRows): ResolvedValue | undefined {
  const reported = group.continueOnError
  if (reported && typeof reported.effective === 'boolean') {
    return { value: reported.effective, provenance: CONTINUE_ON_ERROR_PROVENANCE[reported.source] }
  }
  const groupValue = statedContinueOnError(groupRow)
  if (groupValue !== undefined) return { value: groupValue, provenance: 'group_override' }
  const scenarioValue = statedContinueOnError(scenarioRow)
  if (scenarioValue !== undefined) return { value: scenarioValue, provenance: 'scenario_default' }
  // Without the script, a layer that states nothing leaves the outcome unknown.
  if (!group.scriptConfig) return undefined
  const scriptValue = group.scriptConfig.error_handling?.continue_on_error
  if (typeof scriptValue === 'boolean') return { value: scriptValue, provenance: 'script' }
  return { value: true, provenance: 'scenario_default' }
}

/**
 * The effective runtime settings one group runs with, by canonical group:
 * every path the group row or the scenario/run row supplies (with the layer
 * that wins), the sections a layer replaces whole, and — when the script is
 * known — the key script values no override covers.
 */
export function buildEffectiveRuntimeSummary(group: EffectiveRuntimeGroupSource, scenarioRow?: StoredRuntimeRow): EffectiveRuntimeSummary {
  const rows = [group.row ?? undefined, scenarioRow ?? undefined]
  // Each row's canonical state is built once here, not once per resolved path.
  const prepared = prepareRuntimeRows(rows)
  const singleRows = rows.map(row => prepareRuntimeRows([row]))
  const entries = new Map<string, EffectiveRuntimeEntry>()

  const resolveLayers = (path: string): ResolvedValue | undefined => {
    // The script decides whether a pointer block (jms.tls) exists for a listed leaf inside it.
    const { index, value } = resolveRuntimeRowsValue(path, prepared, group.scriptConfig)
    if (index >= 0) return { value, provenance: LAYER_PROVENANCE[index] }
    if (!group.scriptConfig) return undefined
    const script = effectiveRuntimeValue(path, { script: group.scriptConfig })
    return hasDisplayValue(script.value) ? script : undefined
  }

  // The script's per-VUser cap survives launch only when an iteration schedule, an
  // iteration-terminated script or an open workload model keeps it
  // (applyScheduleIterationAuthority); a duration schedule owns run length otherwise.
  const scheduleKeepsScriptCap = (): boolean => {
    if (group.scheduleTerminationMode?.trim().toLowerCase() === 'iterations') return true
    if (String(resolveLayers('run_logic.termination_mode')?.value ?? '').trim().toLowerCase() === 'iterations') return true
    return String(resolveLayers('run_logic.workload_model')?.value ?? '').trim().toLowerCase() === 'open'
  }

  const resolveIterations = (): ResolvedValue | undefined => {
    const effective = typeof group.iterations === 'number' ? group.iterations : undefined
    if (group.iterationOverrideKnown) {
      if (typeof group.iterationOverride === 'number') return { value: group.iterationOverride, provenance: 'group_override' }
      const fromRows = resolveRuntimeRowsValue(ITERATIONS_PATH, prepared)
      if (fromRows.index >= 0) return { value: fromRows.value, provenance: LAYER_PROVENANCE[fromRows.index] }
      // No layer sets it: an effective count is the script cap an iteration-terminated run kept.
      if (effective !== undefined) return { value: effective, provenance: 'script' }
    } else if (effective !== undefined) {
      // A legacy row: the effective count is known, the layer that set it is not.
      const fromRows = resolveRuntimeRowsValue(ITERATIONS_PATH, prepared)
      if (fromRows.index >= 0 && fromRows.value === effective) return { value: effective, provenance: LAYER_PROVENANCE[fromRows.index] }
      return { value: effective }
    }
    const resolved = resolveLayers(ITERATIONS_PATH)
    if (resolved?.provenance !== 'script' || scheduleKeepsScriptCap()) return resolved
    return { value: resolved.value, provenance: 'script', text: `Script cap ${formatOverrideValue(resolved.value)} (overridden by the schedule)` }
  }

  const resolvePath = (path: string): ResolvedValue | undefined => {
    if (path === ITERATIONS_PATH) return resolveIterations()
    if (path === CONTINUE_ON_ERROR_PATH) return resolveContinueOnError(group, singleRows[0], singleRows[1])
    return resolveLayers(path)
  }

  const add = (path: string, onlyWhenOverridden = false) => {
    if (entries.has(path)) return
    const resolved = resolvePath(path)
    if (!resolved) return
    if (onlyWhenOverridden && resolved.provenance === 'script') return
    const described = describeValue(path, resolved.value)
    entries.set(path, {
      path,
      label: effectiveRuntimeFieldLabel(path),
      provenance: resolved.provenance,
      ...described,
      ...(resolved.text ? { text: resolved.text } : {}),
    })
  }

  // Sections a layer replaces whole come first, so their note leads the leaves.
  // A listed java_vuser overlays the leaves it sets rather than replacing the section.
  rows.forEach((row, rowIndex) => {
    for (const field of rowFields(row)) {
      if (field === 'java_vuser' || pathKind(field).kind !== 'struct') continue
      const winner = resolveRuntimeRowsValue(field, prepared).index
      if (winner !== rowIndex || entries.has(field)) continue
      entries.set(field, {
        path: field,
        label: effectiveRuntimeFieldLabel(field),
        provenance: LAYER_PROVENANCE[rowIndex],
        kind: 'section',
        text: field === 'error_handling'
          ? "Replaced whole; the script's values for this section do not apply, except continue on error, which resolves on its own"
          : "Replaced whole; the script's values for this section do not apply",
      })
    }
  })
  if (group.scriptConfig) {
    for (const path of SCRIPT_KEY_PATHS) add(path)
  } else {
    add(ITERATIONS_PATH)
    add(CONTINUE_ON_ERROR_PATH)
  }
  rows.forEach((row, rowIndex) => {
    for (const field of rowFields(row)) {
      const { value } = resolveRuntimeRowsValue(field, singleRows[rowIndex])
      for (const leaf of leafPaths(field, value)) {
        if (leaf === field && pathKind(field).kind === 'struct') continue
        add(leaf, true)
      }
    }
  })

  const byCategory = new Map<EffectiveRuntimeCategoryId, EffectiveRuntimeEntry[]>()
  for (const entry of entries.values()) {
    const id = effectiveRuntimeCategoryFor(entry.path)
    byCategory.set(id, [...(byCategory.get(id) ?? []), entry])
  }
  const categories: EffectiveRuntimeCategory[] = [
    ...CANONICAL_RUNTIME_GROUPS.map(definition => ({ id: definition.id as EffectiveRuntimeCategoryId, label: definition.label })),
    { id: 'other' as const, label: OTHER_CATEGORY_LABEL },
  ]
    .map(category => ({ ...category, entries: byCategory.get(category.id) ?? [] }))
    .filter(category => category.entries.length > 0)
  const overrideCount = [...entries.values()].filter(entry => entry.provenance === 'group_override' || entry.provenance === 'scenario_default').length
  return { categories, overrideCount, scriptKnown: Boolean(group.scriptConfig) }
}

const NO_OBJECT = {}
type SummaryCache = WeakMap<object, WeakMap<object, WeakMap<object, Map<string, EffectiveRuntimeSummary>>>>
const summaryCache: SummaryCache = new WeakMap()

function cacheLevel<V>(map: WeakMap<object, V>, key: object, create: () => V): V {
  let value = map.get(key)
  if (value === undefined) {
    value = create()
    map.set(key, value)
  }
  return value
}

/**
 * buildEffectiveRuntimeSummary for read-only views, reused while the group row, the
 * scenario row and the script config are the same objects and the group's resolved
 * scalars are unchanged, so a view re-rendering on unrelated state (live history,
 * an expanded row) and a card beside it share one summary. Callers must not
 * change the rows or the returned summary.
 */
export function effectiveRuntimeSummaryFor(group: EffectiveRuntimeGroupSource, scenarioRow?: StoredRuntimeRow): EffectiveRuntimeSummary {
  const scalars = JSON.stringify([
    group.iterations ?? null,
    group.iterationOverride ?? null,
    group.iterationOverrideKnown ?? null,
    group.continueOnError ?? null,
    group.scheduleTerminationMode ?? null,
  ])
  const byScenario = cacheLevel(summaryCache, group.row ?? NO_OBJECT, () => new WeakMap())
  const byScript = cacheLevel(byScenario, scenarioRow ?? NO_OBJECT, () => new WeakMap())
  const byScalars = cacheLevel(byScript, group.scriptConfig ?? NO_OBJECT, () => new Map<string, EffectiveRuntimeSummary>())
  let summary = byScalars.get(scalars)
  if (!summary) {
    summary = buildEffectiveRuntimeSummary(group, scenarioRow)
    byScalars.set(scalars, summary)
  }
  return summary
}
