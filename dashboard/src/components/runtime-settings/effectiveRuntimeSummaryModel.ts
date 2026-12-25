import type { PartialRuntimeSettingsOverride, RuntimeSettingsOverride } from '../../types/runtimeSettings'
import { RUNTIME_CONFIG_FIELDS, runtimeConfigField, runtimeConfigFieldDisplayLabel } from '../../types/generated/runtimeConfigCatalog'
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
  runtimeProtocolFamily,
  type PreparedRuntimeRows,
} from '../runtimeSettingsModel'
import {
  CANONICAL_RUNTIME_GROUPS,
  catalogProtocolName,
  getCanonicalGroupForPath,
  type CanonicalRuntimeGroupId,
  type RuntimeValueProvenance,
} from './canonicalRuntimeTaxonomy'
import { CONTINUE_ON_ERROR_POLICY_LABEL } from './runtimeValueProvenance'
import { browserReadsRuntimePath } from './browserSharedRuntimePaths'
import {
  isCredentialShapedValue,
  protocolCredentialLeaves,
  protocolLeafSecretBearing,
  secretNameFieldIssue,
  type ProtocolCredentialLeaf,
} from './protocolCredentialLeaves'
import { PROTOCOL_OVERRIDE_OPTION_LABELS } from './protocolOverrideFieldSpecs'
import { RUNTIME_CATALOG_FIELDS } from './runtimeCatalogFieldMirror'
import {
  AUTH_TYPE_OPTIONS,
  IP_VERSION_OPTIONS,
  LOG_LEVEL_OPTIONS,
  PROXY_MODE_OPTIONS,
  SCENARIO_OVERRIDE_SELECT_OPTIONS,
  runtimeSelectOptionLabel,
  type OverrideOption,
} from './scenarioOverrideOptions'
import { formatRuntimeUnitValue } from '../runtimeTiming'
import { REDACTED_SECRET, formatOverrideValue } from './scenarioOverrideValues'
import { describeDeviceList } from '../deviceListModel'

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
  /** The badge text when it is not the provenance's own label (the continue-on-error policy default). */
  provenanceLabel?: string
}

export type EffectiveRuntimeCategoryId = CanonicalRuntimeGroupId | 'other'

export interface EffectiveRuntimeCategory {
  id: EffectiveRuntimeCategoryId
  label: string
  entries: EffectiveRuntimeEntry[]
}

export interface EffectiveRuntimeSummary {
  categories: EffectiveRuntimeCategory[]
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

/**
 * Per protocol family, the further paths a summary shows from the script (the
 * endpoint and the main timeout), so a native-protocol group shows its own
 * settings rather than HTTP ones only. Never a credential path.
 */
export const PROTOCOL_SCRIPT_KEY_PATHS: Readonly<Record<string, readonly string[]>> = {
  kafka: ['kafka.brokers', 'kafka.topic', 'kafka.client_id', 'kafka.acks'],
  jms: ['jms.provider', 'jms.broker_url', 'jms.destination', 'jms.timeout_ms'],
  eventhubs: ['eventhubs.namespace', 'eventhubs.event_hub', 'eventhubs.consumer_group', 'eventhubs.timeout_ms'],
  grpc: ['grpc.authority', 'grpc.plain_text', 'grpc.timeout_ms'],
  database: ['database.driver', 'database.query_timeout_ms', 'database.max_rows'],
  network: ['network.host', 'network.port', 'network.timeout_ms'],
  appium: ['appium.server_url', 'appium.element_timeout_ms', 'appium.session_timeout_ms'],
  java_http: ['java_http.codec', 'java_http.content_type'],
}

// Catalog rows by bare path (no config. prefix) with the protocols that read them,
// and every protocol a row names, so a summary can tell a known protocol.
const CATALOG_PROTOCOLS_BY_PATH: ReadonlyArray<readonly [string, readonly string[]]> = RUNTIME_CONFIG_FIELDS
  .map(field => [field.path.replace(/^config\./, ''), field.protocols] as const)
const CATALOG_PROTOCOL_NAMES: ReadonlySet<string> = new Set(RUNTIME_CONFIG_FIELDS.flatMap(field => field.protocols).filter(protocol => protocol !== '*'))
const pathAppliesCache = new Map<string, boolean>()

/**
 * Whether a group running protocol reads an override or script path, by the
 * catalog's protocol lists: a catalog row decides by its own list; a struct
 * (a whole http or kafka section, http.proxy) applies when any row under it
 * does; a path the catalog does not cover (env, redaction rules, script
 * metadata) applies everywhere. A browser group reads only the shared HTTP
 * rows of http and browser_emulation (browserReadsRuntimePath). A group with
 * no protocol, or one the catalog does not name, keeps every path.
 */
export function effectiveRuntimePathAppliesToProtocol(path: string, protocol?: string): boolean {
  if (!protocol?.trim()) return true
  const name = catalogProtocolName(protocol)
  if (!CATALOG_PROTOCOL_NAMES.has(name)) return true
  if (name === 'browser' && !browserReadsRuntimePath(path)) return false
  const bare = path.trim().replace(/^config\./, '')
  const key = `${name}\u0000${bare}`
  const cached = pathAppliesCache.get(key)
  if (cached !== undefined) return cached
  const reads = (protocols: readonly string[]) => protocols.includes('*') || protocols.includes(name)
  const own = CATALOG_PROTOCOLS_BY_PATH.find(([row]) => row === bare)
  let applies: boolean
  if (own) {
    applies = reads(own[1])
  } else {
    // A key under a map row (http.default_headers.NAME) follows its map.
    const holder = CATALOG_PROTOCOLS_BY_PATH.find(([row]) => bare.startsWith(`${row}.`))
    const under = CATALOG_PROTOCOLS_BY_PATH.filter(([row]) => row.startsWith(`${bare}.`))
    applies = holder ? reads(holder[1]) : under.length === 0 || under.some(([, protocols]) => reads(protocols))
  }
  pathAppliesCache.set(key, applies)
  return applies
}

/** The script key paths a summary shows for a group running protocol. */
export function scriptKeyPathsForProtocol(protocol?: string): readonly string[] {
  return [...SCRIPT_KEY_PATHS, ...(PROTOCOL_SCRIPT_KEY_PATHS[runtimeProtocolFamily(protocol)] ?? [])]
}

// Catalog fields take their label (and unit) from pkg/dsl/config_catalog.go
// through the generated catalog, so the debugger, the scenario views and the
// read-only views (preview, manifest, run report, archive) agree with every
// other surface. These name the whole-section rows the catalog does not list.
const FIELD_LABELS: Readonly<Record<string, string>> = {
  env: 'Environment variables',
  redaction_rules: 'Redaction rules',
  'transaction_sla': 'Transaction SLAs',
  'http.tls': 'TLS settings',
  soap: 'SOAP settings',
  'soap.ws_security': 'WS-Security',
  // A block whose presence is the setting (sent or not); only its TTL is a catalog field.
  'soap.ws_security.timestamp': 'WS-Security timestamp',
}

const LABEL_WORDS: Readonly<Record<string, string>> = {
  http: 'HTTP', https: 'HTTPS', tls: 'TLS', soap: 'SOAP', url: 'URL', urls: 'URLs', ws: 'WS', ms: '(ms)', sla: 'SLA',
  ip: 'IP', ips: 'IPs', jdk: 'JDK', jvm: 'JVM', vm: 'VM', dns: 'DNS', html: 'HTML', quic: 'QUIC', pac: 'PAC',
  ca: 'CA', id: 'ID', tps: 'TPS', tpm: 'TPM', rpm: 'RPM', ttl: 'TTL', mime: 'MIME', vusers: 'VUsers', csv: 'CSV',
  har: 'HAR', jwt: 'JWT', aimd: 'AIMD', ept: 'EPT', xbootclasspath: 'Xbootclasspath',
  jms: 'JMS', grpc: 'gRPC', eventhubs: 'Event Hubs', websocket: 'WebSocket', sasl: 'SASL', oauth: 'OAuth', dsn: 'DSN',
  ssl: 'SSL', jmeter: 'JMeter', llm: 'LLM', kafka: 'Kafka', aad: 'AAD',
}

const SECTION_WORDS: Readonly<Record<string, string>> = {
  env: 'Environment variable',
  java_vuser: 'Java VUser',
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
  return Object.prototype.hasOwnProperty.call(FIELD_LABELS, path) || runtimeConfigFieldDisplayLabel(path) !== undefined
}

/** A sentence-case label for a canonical override path. */
export function effectiveRuntimeFieldLabel(path: string): string {
  const known = FIELD_LABELS[path] ?? runtimeConfigFieldDisplayLabel(path)
  if (known) return known
  const [root, ...rest] = path.split('.')
  if (root === 'env' && rest.length > 0) return `Environment variable ${rest.join('.')}`
  // A map key (a header name, a client property such as max.request.size) is kept verbatim, whole.
  const map = mapPrefix(path)
  if (map) return `${effectiveRuntimeFieldLabel(map)} ${path.slice(map.length + 1)}`
  const rootWord = SECTION_WORDS[root] ?? LABEL_WORDS[root.toLowerCase()]
  const words = [...(rootWord ? [rootWord] : humanize(root)), ...rest.flatMap(segment => humanize(segment))]
  const text = words.join(' ')
  // A table word keeps its own case (gRPC); a humanized word starts the sentence.
  return rootWord ? text : text.charAt(0).toUpperCase() + text.slice(1)
}

/**
 * A field's label in an editor (the scenario group editor): the name the
 * read-only views give the path (the catalog label with its unit), so editing
 * and reviewing a setting use one name. A control that takes another unit
 * (seconds for a millisecond field) names that unit instead.
 */
export function editorRuntimeFieldLabel(path: string, unit?: string): string {
  return (unit ? runtimeConfigFieldDisplayLabel(path, { unit }) : undefined) ?? effectiveRuntimeFieldLabel(path)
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

const SECRET_REFERENCE = /^\{\{\s*secret\.\s*([A-Za-z0-9_.-]{1,249})(?::[A-Za-z][A-Za-z0-9_]{0,31})?\s*\}\}$/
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
  // Then the one label a select value carries on every surface (the Author and protocol tabs).
  return options?.find(option => option.value.toLowerCase() === wanted)?.label ?? runtimeSelectOptionLabel(path, value.trim())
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
  if (path === 'appium.devices') return { kind: Array.isArray(value) && value.length > 0 ? 'value' : 'cleared', text: describeDeviceList(value) }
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
  if (path.startsWith('transaction_sla.transactions.') && isPlainObject(value)) {
    if (value.disabled === true) return { kind: 'value', text: 'Excluded from SLA' }
    const parts: string[] = []
    if (typeof value.threshold_ms === 'number' && Number.isFinite(value.threshold_ms)) {
      parts.push(`≤ ${formatRuntimeUnitValue(value.threshold_ms, 'ms')}`)
    }
    if (typeof value.required_met_pct === 'number' && Number.isFinite(value.required_met_pct)) {
      parts.push(`must meet ${value.required_met_pct}%`)
    }
    if (parts.length > 0) return { kind: 'value', text: parts.join(' · ') }
    return { kind: 'cleared', text: 'Not set (inherits)' }
  }
  if (isPlainObject(value)) return { kind: 'value', text: describeObjectFields(path, value) }
  // A millisecond or byte value reads in its unit with the hint the editors show ("45000 ms (45 s)").
  if (typeof value === 'number' && Number.isFinite(value)) {
    const unit = runtimeConfigField(path)?.unit
    if (unit === 'ms' || unit === 'bytes') return { kind: 'value', text: formatRuntimeUnitValue(value, unit) }
  }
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
  transaction_sla: 'errors_logging_diagnostics',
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

type ResolvedValue = { value: unknown; provenance?: RuntimeValueProvenance; provenanceLabel?: string; text?: string }

/** The provenance of each continue-on-error source the API reports (continue_on_error_policy.go). */
const CONTINUE_ON_ERROR_PROVENANCE: Readonly<Record<string, RuntimeValueProvenance>> = {
  group: 'group_override',
  scenario: 'scenario_default',
  script: 'script',
}

/** Continue on error no layer states: the policy's default, not a value the scenario row holds. */
const CONTINUE_ON_ERROR_POLICY_DEFAULT = { provenance: 'engine_default', provenanceLabel: CONTINUE_ON_ERROR_POLICY_LABEL } as const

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
    if (reported.source === 'scenario_default') return { value: reported.effective, ...CONTINUE_ON_ERROR_POLICY_DEFAULT }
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
  return { value: true, ...CONTINUE_ON_ERROR_POLICY_DEFAULT }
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
  // Only the settings the group's protocol reads are listed: a Kafka group
  // lists no HTTP rows, and a browser group only the shared HTTP rows (its
  // transport, proxy, TLS and auth come from config.browser).
  const applies = (path: string) => effectiveRuntimePathAppliesToProtocol(path, group.protocol)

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
    // A script cap of 0 sets no cap, so there is nothing for the schedule to override.
    if (Number(resolved.value) === 0) return undefined
    return { value: resolved.value, provenance: 'script', text: `Script cap ${formatOverrideValue(resolved.value)} (overridden by the schedule)` }
  }

  const resolvePath = (path: string): ResolvedValue | undefined => {
    if (path === ITERATIONS_PATH) return resolveIterations()
    if (path === CONTINUE_ON_ERROR_PATH) return resolveContinueOnError(group, singleRows[0], singleRows[1])
    return resolveLayers(path)
  }

  const add = (path: string, onlyWhenOverridden = false) => {
    if (entries.has(path) || !applies(path)) return
    const resolved = resolvePath(path)
    if (!resolved) return
    if (onlyWhenOverridden && resolved.provenance === 'script') return
    const described = describeValue(path, resolved.value)
    entries.set(path, {
      path,
      label: effectiveRuntimeFieldLabel(path),
      provenance: resolved.provenance,
      ...(resolved.provenanceLabel ? { provenanceLabel: resolved.provenanceLabel } : {}),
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
      if (winner !== rowIndex || entries.has(field) || !applies(field)) continue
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
    for (const path of scriptKeyPathsForProtocol(group.protocol)) add(path)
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
  return { categories, scriptKnown: Boolean(group.scriptConfig) }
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
    // The script key paths a summary shows depend on the protocol.
    group.protocol ?? null,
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
