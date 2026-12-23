import type {
  TransactionSLARule,
} from '../types/goals'
import type {
  BrowserEmulationCatalog,
  BrowserEmulationConfig,
  DFETransform,
  RunLogicBlock,
  RunLogicChild,
  ScriptActionDefinition,
  ScriptConfig,
  ScriptDefinition,
  SOAPConfig,
} from '../types/scripts'
import { jmsConfigForProtocol, jmsProviderForProtocol } from './scriptEditorHelpers'
import {
  containerChildSteps,
  outlineContainerKind,
} from './scriptEditorWorkbench'
import { createKafkaDraft } from './scriptDraftFactories'
import { summarizeScriptTransactionSlaCoverage } from './scriptTransactionSlaModel'
import { effectiveThinkTimeLabel } from './thinkTimeConfig'
import { formatLogLevel } from './runtimeSettingsModel'
import { effectiveHttpProxyMode } from './proxyCredentialSecrets'
import {
  emptyActionForProtocol,
} from './scriptActionTemplates'

import {
  HTTP_TRANSPORT_PANEL_HEADINGS,
  HTTP_TRANSPORT_TAB_OPTIONS,
  RUNTIME_SETTINGS_SECTION_IDS,
  SCRIPT_PROTOCOL_OPTIONS,
  baseUrlFieldLabel,
  formatScriptProtocolLabel,
  getRuntimeProtocolCapabilities,
  httpTransportTabIsAvailable,
  isUnrunnableLegacyHTTPProtocol,
  runtimeSettingsSectionIsAvailable,
  type HTTPTransportTabId,
  type RuntimeProtocolCapabilities,
  type RuntimeProtocolContext,
  type RuntimeSettingsSectionId,
} from './runtimeProtocolCapabilities'

export {
  SCRIPT_PROTOCOL_OPTIONS,
  RUNTIME_SETTINGS_SECTION_IDS,
  HTTP_TRANSPORT_TAB_OPTIONS,
  HTTP_TRANSPORT_PANEL_HEADINGS,
  getRuntimeProtocolCapabilities,
  runtimeSettingsSectionIsAvailable,
  httpTransportTabIsAvailable,
  isUnrunnableLegacyHTTPProtocol,
  formatScriptProtocolLabel,
  baseUrlFieldLabel,
}
export type {
  RuntimeSettingsSectionId,
  HTTPTransportTabId,
  RuntimeProtocolCapabilities,
  RuntimeProtocolContext,
}

export interface ScriptRuntimeSummary {
  httpProxyMode: string
  httpProxySummary: string
  logLevelLabel: string
  runLogicLabel: string
  thinkTimeLabel: string
  transactionSlaSummary: string
}

// FALLBACK_BROWSER_EMULATION_CATALOG seeds the Browser Emulation dropdowns
// until GET /api/v1/dsl/browser-emulation-catalog resolves (and in tests). It
// mirrors the controller catalog in pkg/dsl/catalog_browser_emulation.go.
export const FALLBACK_BROWSER_EMULATION_CATALOG: BrowserEmulationCatalog = {
  browsers: [
    { type: 'chrome', label: 'Google Chrome', versions: ['126', '120', '109'], platforms: ['windows', 'macos', 'linux', 'android'] },
    { type: 'edge', label: 'Microsoft Edge', versions: ['126', '120'], platforms: ['windows', 'macos'] },
    { type: 'firefox', label: 'Mozilla Firefox', versions: ['127', '115'], platforms: ['windows', 'macos', 'linux'] },
    { type: 'safari', label: 'Apple Safari', versions: ['17', '16'], platforms: ['macos', 'ios'] },
    { type: 'ie', label: 'Microsoft Internet Explorer', versions: ['11', '10'], platforms: ['windows'] },
  ],
  platforms: [
    { id: 'windows', label: 'Windows' },
    { id: 'macos', label: 'macOS' },
    { id: 'linux', label: 'Linux' },
    { id: 'android', label: 'Android' },
    { id: 'ios', label: 'iOS' },
  ],
  languages: [
    { tag: 'en-US', label: 'English (United States)' },
    { tag: 'en-GB', label: 'English (United Kingdom)' },
    { tag: 'de-DE', label: 'German (Germany)' },
    { tag: 'fr-FR', label: 'French (France)' },
    { tag: 'es-ES', label: 'Spanish (Spain)' },
    { tag: 'pt-BR', label: 'Portuguese (Brazil)' },
    { tag: 'it-IT', label: 'Italian (Italy)' },
    { tag: 'nl-NL', label: 'Dutch (Netherlands)' },
    { tag: 'ja-JP', label: 'Japanese (Japan)' },
    { tag: 'zh-CN', label: 'Chinese (Simplified, China)' },
    { tag: 'ko-KR', label: 'Korean (Korea)' },
    { tag: 'hi-IN', label: 'Hindi (India)' },
  ],
}

export function formatBrowserEmulationSummary(emulation?: BrowserEmulationConfig | null): string {
  if (!emulation || !emulation.mode) return 'Engine default'
  if (emulation.mode === 'custom') return 'Custom UA'
  const parts = [emulation.browser_type || 'browser']
  if (emulation.browser_version) parts.push(emulation.browser_version)
  const label = parts.join(' ')
  return emulation.platform ? `${label} · ${emulation.platform}` : label
}

export {
  formatMillisecondsAsSecondsLabel,
  formatMillisecondsAsSecondsValue,
  parseSecondsInputAsMilliseconds,
} from './runtimeTiming'

export function buildScriptRuntimeSummary(
  script: Pick<ScriptDefinition, 'config'> & {
    name?: string
    init?: ScriptDefinition['init']
    actions?: ScriptDefinition['actions']
    teardown?: ScriptDefinition['teardown']
  },
): ScriptRuntimeSummary {
  const httpProxyMode = effectiveHttpProxyMode(script.config)
  const httpProxySummary = httpProxyMode === 'system'
    ? 'System proxy'
    : httpProxyMode === 'pac' ? 'PAC script' : httpProxyMode === 'custom' && script.config.http?.proxy?.url
      ? 'Proxy configured'
      : 'Default'
  // Worded like every other summary ("Gaussian · 3000 ms (3 s) × 1"), and
  // "No think-time delay" for a script whose think time runs none.
  const thinkTimeLabel = effectiveThinkTimeLabel(script.config)
  const runLogic = script.config.run_logic
  const runLogicLabel = runLogic?.global_iterations !== undefined
    ? `${runLogic.global_iterations} shared iterations`
    : runLogic?.max_transactions !== undefined
      ? `${runLogic.max_transactions} max transactions`
      : runLogic?.iterations !== undefined
        ? `${runLogic.iterations} iterations`
        : 'Run until duration'
  const emittingNames = script.actions || script.init || script.teardown
    ? collectScriptTransactionNames({
        name: script.name,
        config: script.config,
        init: script.init || [],
        actions: script.actions || [],
        teardown: script.teardown || [],
      })
    : []
  return {
    httpProxyMode,
    httpProxySummary,
    logLevelLabel: formatLogLevel(script.config.log?.level || 'standard') ?? 'Standard',
    runLogicLabel,
    thinkTimeLabel,
    transactionSlaSummary: summarizeScriptTransactionSlaCoverage(script, emittingNames),
  }
}

export function formatKeyValueLines(values?: Record<string, string>): string {
  return Object.entries(values || {}).map(([key, value]) => `${key}=${value}`).join('\n')
}

export function parseKeyValueLines(value: string): Record<string, string> {
  return value
    .split(/\r?\n/)
    .map(line => line.trim())
    .filter(Boolean)
    .reduce<Record<string, string>>((acc, line) => {
      const separator = line.indexOf('=')
      if (separator === -1) {
        acc[line] = ''
        return acc
      }
      const key = line.slice(0, separator).trim()
      const itemValue = line.slice(separator + 1).trim()
      if (key) acc[key] = itemValue
      return acc
    }, {})
}

export function formatLineList(values?: string[]): string {
  return (values || []).join('\n')
}

export function parseLineList(value: string): string[] {
  return value.split(/\r?\n/).map(line => line.trim()).filter(Boolean)
}

// Java VM arguments are already exact argv tokens. Preserve every byte within
// a non-empty line; trimming here would silently change a property value.
export function parseExactLineList(value: string): string[] {
  return value.split(/\r?\n/).filter(line => line.length > 0)
}

export function formatDFEChain(value?: DFETransform[]): string {
  return (value || [])
    .map((transform) => {
      const type = transform.type?.trim()
      if (!type) return ''
      const options = Object.entries(transform.options || {})
        .filter(([key, optionValue]) => key.trim() && optionValue)
        .sort(([left], [right]) => left.localeCompare(right))
        .map(([key, optionValue]) => `${key}=${optionValue}`)
      return [type, ...options].join(' ')
    })
    .filter(Boolean)
    .join('\n')
}

export function parseDFEChain(value: string): DFETransform[] {
  return value
    .split(/\r?\n/)
    .map(line => line.trim())
    .filter(Boolean)
    .map((line) => {
      const [type, ...optionTokens] = line.split(/\s+/)
      const options = optionTokens.reduce<Record<string, string>>((acc, token) => {
        const separator = token.indexOf('=')
        if (separator <= 0 || separator === token.length - 1) return acc
        const key = token.slice(0, separator).trim()
        const optionValue = token.slice(separator + 1).trim()
        if (key && optionValue) acc[key] = optionValue
        return acc
      }, {})
      return Object.keys(options).length > 0 ? { type, options } : { type }
    })
}

export const SOAP11_ENVELOPE_NAMESPACE = 'http://schemas.xmlsoap.org/soap/envelope/'
export const SOAP12_ENVELOPE_NAMESPACE = 'http://www.w3.org/2003/05/soap-envelope'

export function defaultSOAPEnvelopeNamespace(version?: string): string {
  return version === '1.2' ? SOAP12_ENVELOPE_NAMESPACE : SOAP11_ENVELOPE_NAMESPACE
}

export function syncSOAPEnvelopeNamespace(
  version: string,
  namespaces?: Record<string, string>,
  previousVersion?: string,
): Record<string, string> {
  const nextNamespaces = { ...(namespaces || {}) }
  const currentEnvelope = nextNamespaces.soapenv?.trim()
  const previousEnvelope = defaultSOAPEnvelopeNamespace(previousVersion)
  if (!currentEnvelope || currentEnvelope === previousEnvelope) {
    nextNamespaces.soapenv = defaultSOAPEnvelopeNamespace(version)
  }
  return nextNamespaces
}

export interface ImportedRuntimeSettingsDestination {
  section: RuntimeSettingsSectionId
  httpTransportTab?: HTTPTransportTabId
}

export function getImportedRuntimeSettingsDestination(area?: string | null): ImportedRuntimeSettingsDestination | null {
  switch (area?.trim().toLowerCase()) {
    case 'target_identity':
    case 'target & identity':
    case 'script configuration': return { section: 'script_config' }
    case 'think_time':
    case 'think time': return { section: 'think' }
    case 'pacing': return { section: 'pacing' }
    case 'run_logic_pacing':
    case 'run logic & pacing':
    case 'run logic': return { section: 'runlogic' }
    case 'errors_logging_diagnostics':
    case 'errors, logging & diagnostics':
    case 'error handling': return { section: 'errors' }
    case 'logging': return { section: 'log' }
    case 'transport_connections':
    case 'transport & connections': return { section: 'http', httpTransportTab: 'connection' }
    case 'http': return { section: 'http' }
    case 'proxy': return { section: 'http', httpTransportTab: 'proxy' }
    case 'authentication': return { section: 'http', httpTransportTab: 'authentication' }
    case 'security_proxy_auth':
    case 'security, proxy & auth':
    case 'security':
    case 'tls':
    case 'ssl':
    case 'tls / ssl': return { section: 'http', httpTransportTab: 'tls' }
    case 'protocol_behavior_session':
    case 'protocol behavior & session': return { section: 'http', httpTransportTab: 'request_defaults' }
    case 'browser emulation': return { section: 'browser_emulation' }
    case 'web http/html':
    case 'web runtime': return { section: 'web_runtime' }
    case 'soap':
    case 'soap settings': return { section: 'soap' }
    case 'java http':
    case 'java over http': return { section: 'java_http' }
    case 'java vm':
    case 'java environment':
    case 'java environment settings': return { section: 'java_vuser' }
    case 'jms': return { section: 'jms' }
    case 'websocket': return { section: 'websocket' }
    case 'grpc': return { section: 'grpc' }
    case 'database':
    case 'database runtime': return { section: 'database' }
    case 'network':
    case 'network runtime': return { section: 'network' }
    default: return null
  }
}

export function getImportedRuntimeSectionId(area?: string | null): RuntimeSettingsSectionId | null {
  return getImportedRuntimeSettingsDestination(area)?.section ?? null
}

export function formatRuntimeSettingStatusLabel(status: string): string {
  switch (status) {
    case 'executed': return 'Executed'
    case 'partial': return 'Partial'
    case 'compatibility_only': return 'Compatibility-only'
    case 'blocked': return 'Blocked'
    case 'non_applicable': return 'Non-applicable'
    default: return status.replace(/_/g, ' ')
  }
}

const PRESERVED_AREA_CASE: ReadonlyMap<string, string> = new Map(
  ['HTTP', 'HTML', 'HTTPS', 'QUIC', 'TLS', 'SSL', 'SOAP', 'JMS', 'Java', 'VM', 'gRPC', 'WebSocket', 'WinINet'].map(term => [term.toLowerCase(), term]),
)

export function formatParityAreaButtonLabel(area: string): string {
  const formatted = area
    .replace(/_/g, ' ')
    .split(/(\s+|\/)/)
    .map(token => PRESERVED_AREA_CASE.get(token.toLowerCase()) ?? token.toLowerCase())
    .join('')
  return `Open ${formatted} settings`
}

/** Per-key classification the importer records for every selected cfg/usp key. */
export interface ImportedRuntimeSettingDisposition {
  reason?: string
  status?: string
  source_state?: 'explicit' | 'unset_or_unused'
  parity_id?: string
  fields?: string[]
  note?: string
}

export type ImportedRuntimeFileSections = Record<string, Record<string, string>>
export type ImportedRuntimeDispositions = Record<string, Record<string, Record<string, ImportedRuntimeSettingDisposition>>>

function asRecord(value: unknown): Record<string, unknown> | null {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null
  return value as Record<string, unknown>
}

/** Reads metadata.import.preserved.runtime_files (file → section → key → raw value). */
export function readImportedRuntimeFiles(importMeta?: { preserved?: Record<string, unknown> } | null): Record<string, ImportedRuntimeFileSections> {
  const files = asRecord(importMeta?.preserved?.runtime_files)
  if (!files) return {}
  const result: Record<string, ImportedRuntimeFileSections> = {}
  for (const [fileName, rawSections] of Object.entries(files)) {
    const sections = asRecord(rawSections)
    if (!sections) continue
    const fileSections: ImportedRuntimeFileSections = {}
    for (const [sectionName, rawKeys] of Object.entries(sections)) {
      const keys = asRecord(rawKeys)
      if (!keys) continue
      const sectionKeys: Record<string, string> = {}
      for (const [key, value] of Object.entries(keys)) {
        sectionKeys[key] = typeof value === 'string' ? value : value == null ? '' : String(value)
      }
      fileSections[sectionName] = sectionKeys
    }
    if (Object.keys(fileSections).length > 0) result[fileName] = fileSections
  }
  return result
}

/** Reads metadata.import.preserved.runtime_setting_dispositions (file → section → key → disposition). */
export function readImportedRuntimeSettingDispositions(importMeta?: { preserved?: Record<string, unknown> } | null): ImportedRuntimeDispositions {
  const files = asRecord(importMeta?.preserved?.runtime_setting_dispositions)
  if (!files) return {}
  const result: ImportedRuntimeDispositions = {}
  for (const [fileName, rawSections] of Object.entries(files)) {
    const sections = asRecord(rawSections)
    if (!sections) continue
    const fileSections: Record<string, Record<string, ImportedRuntimeSettingDisposition>> = {}
    for (const [sectionName, rawKeys] of Object.entries(sections)) {
      const keys = asRecord(rawKeys)
      if (!keys) continue
      const sectionKeys: Record<string, ImportedRuntimeSettingDisposition> = {}
      for (const [key, value] of Object.entries(keys)) {
        const record = asRecord(value)
        if (!record) continue
        const rawStatus = typeof record.status === 'string' ? record.status.trim() : undefined
        const rawSourceState = typeof record.source_state === 'string' ? record.source_state.trim() : ''
        const sourceState: 'explicit' | 'unset_or_unused' | undefined = rawStatus === 'non_applicable'
          ? 'unset_or_unused'
          : rawStatus && rawSourceState === 'explicit'
            ? 'explicit'
            : undefined
        sectionKeys[key] = {
          reason: typeof record.reason === 'string' ? record.reason : undefined,
          status: rawStatus,
          ...(sourceState ? { source_state: sourceState } : {}),
          parity_id: typeof record.parity_id === 'string' ? record.parity_id : undefined,
          fields: Array.isArray(record.fields) ? record.fields.filter((field): field is string => typeof field === 'string') : undefined,
          note: typeof record.note === 'string' ? record.note : undefined,
        }
      }
      fileSections[sectionName] = sectionKeys
    }
    if (Object.keys(fileSections).length > 0) result[fileName] = fileSections
  }
  return result
}

export function formatRuntimeDispositionLabel(disposition?: ImportedRuntimeSettingDisposition): string {
  switch (disposition?.status) {
    case 'mapped':
      return disposition.fields?.length ? `Mapped → ${disposition.fields[0]}` : 'Mapped'
    case 'compatibility_only': return 'Preserved (explicit)'
    case 'non_applicable': return 'Unused / not set'
    default: return 'Unclassified'
  }
}

// The reasons pkg/convert/enterprisearchive stamps on a source-key disposition.
const RUNTIME_DISPOSITION_REASON_LABELS: ReadonlyMap<string, string> = new Map([
  ['disabled_feature', 'Disabled in source'],
  ['protocol_mismatch', 'Not used by this protocol'],
  ['superseded_setting', 'Superseded by active profile'],
  ['unused_mode_value', 'Unused mode value'],
  ['operation_absent', 'Operation absent in script'],
  ['source_tool_metadata', 'Source tool metadata'],
  ['unverified_semantics', 'Unverified semantics'],
  ['apex_managed_behavior', 'Managed by APEX Load'],
])

/** The reader-facing label of a disposition reason; '' without one. */
export function formatRuntimeDispositionReason(reason?: string): string {
  const code = reason?.trim() || ''
  const text = code.replace(/_/g, ' ')
  return RUNTIME_DISPOSITION_REASON_LABELS.get(code) ?? text.charAt(0).toUpperCase() + text.slice(1)
}

/** The per-status counts, in the words the disposition badges use. */
export function runtimeDispositionSummaryText(summary: { mapped: number; compatibility: number; nonApplicable: number; unclassified: number }): string {
  return `${summary.mapped} mapped · ${summary.compatibility} preserved (explicit) · ${summary.nonApplicable} unused / not set${summary.unclassified > 0 ? ` · ${summary.unclassified} unclassified` : ''}`
}

/** Counts dispositions by status across every file/section for summary text. */
export function summarizeImportedRuntimeDispositions(dispositions: ImportedRuntimeDispositions): { mapped: number; compatibility: number; nonApplicable: number; unclassified: number; total: number } {
  const summary = { mapped: 0, compatibility: 0, nonApplicable: 0, unclassified: 0, total: 0 }
  for (const sections of Object.values(dispositions)) {
    for (const keys of Object.values(sections)) {
      for (const disposition of Object.values(keys)) {
        summary.total++
        switch (disposition.status) {
          case 'mapped': summary.mapped++; break
          case 'compatibility_only': summary.compatibility++; break
          case 'non_applicable': summary.nonApplicable++; break
          default: summary.unclassified++
        }
      }
    }
  }
  return summary
}

// One projection for ScriptConfig → RuntimeSettingsOverride across every
// surface (it also carries java_vuser, which an older local copy here missed).
export { runtimeOverrideFromScriptConfig } from './runtimeSettingsModel'

type SOAPWSSecurity = NonNullable<SOAPConfig['ws_security']>
type SOAPUsernameToken = NonNullable<SOAPWSSecurity['username_token']>

/** A token with no username, no password and only default flags emits no header; it only fails validation. */
function soapUsernameTokenIsEmpty(token: SOAPUsernameToken): boolean {
  return !token.username && !token.password && !token.nonce && !token.created &&
    (!token.password_type || token.password_type === 'text')
}

function pruneSOAPWSSecurity(ws: SOAPWSSecurity): SOAPWSSecurity | undefined {
  const next: SOAPWSSecurity = { ...ws }
  if (next.username_token && soapUsernameTokenIsEmpty(next.username_token)) delete next.username_token
  return Object.keys(next).length === 0 ? undefined : next
}

/**
 * Sets one username_token leaf of config.soap.ws_security. A token emptied back
 * to its defaults is dropped (validation requires a username and password on any
 * token), and so is a ws_security block left with nothing in it.
 */
export function patchSOAPWSSecurity(
  ws: SOAPConfig['ws_security'],
  path: `username_token.${keyof SOAPUsernameToken}`,
  value: string | boolean,
): SOAPConfig['ws_security'] {
  const key = path.slice('username_token.'.length) as keyof SOAPUsernameToken
  const token = { ...(ws?.username_token || {}), [key]: value } as SOAPUsernameToken
  return pruneSOAPWSSecurity({ ...(ws || {}), username_token: token })
}

/** The timestamp block's presence is the on/off switch: the runtime sends a wsu:Timestamp whenever it exists. */
export function setSOAPTimestampEnabled(ws: SOAPConfig['ws_security'], enabled: boolean): SOAPConfig['ws_security'] {
  if (enabled) return { ...(ws || {}), timestamp: ws?.timestamp || {} }
  const next = { ...(ws || {}) }
  delete next.timestamp
  return pruneSOAPWSSecurity(next)
}

/** Sets the timestamp TTL; an empty or non-positive TTL keeps the timestamp on with the 300 s runtime default. */
export function setSOAPTimestampTTL(ws: SOAPConfig['ws_security'], ttlSeconds: number | undefined): SOAPConfig['ws_security'] {
  const timestamp: NonNullable<SOAPWSSecurity['timestamp']> = { ...(ws?.timestamp || {}) }
  if (ttlSeconds === undefined || !Number.isFinite(ttlSeconds) || ttlSeconds <= 0) delete timestamp.ttl_seconds
  else timestamp.ttl_seconds = Math.trunc(ttlSeconds)
  return { ...(ws || {}), timestamp }
}

export interface ScriptProtocolTransition {
  script: ScriptDefinition
  selectedFirstAction: boolean
}

/**
 * Applies the protocol-specific runtime defaults used by the editor. The transform
 * is pure so protocol changes can be characterized without mounting React, and it
 * deliberately uses nullish defaults for numeric/boolean fields so explicit zero
 * and false values survive a round trip.
 */
export function transitionScriptProtocol(script: ScriptDefinition, protocol: string): ScriptProtocolTransition {
  let base = script
  if (script.protocol !== protocol) {
    // Switching again on a new draft replaces what the previous switch
    // seeded: its untouched first action and its untouched protocol block.
    const seeded = seededProtocolState(script.protocol)
    base = structuredClone(script)
    if (isUntouchedProtocolSeed(script)) base.actions = []
    const previousBlock = protocolConfigBlock(script.protocol)
    if (previousBlock && previousBlock !== protocolConfigBlock(protocol)
      && JSON.stringify(base.config?.[previousBlock]) === JSON.stringify(seeded.config[previousBlock])) {
      delete base.config[previousBlock]
    }
  }
  return applyProtocolDefaults(base, protocol)
}

/** The config block a protocol's runtime defaults live in. */
function protocolConfigBlock(protocol: string | undefined): keyof ScriptDefinition['config'] | undefined {
  const normalized = (protocol || '').trim().toLowerCase()
  if (jmsProviderForProtocol(normalized)) return 'jms'
  switch (normalized) {
    case 'soap': case 'java_http': case 'eventhubs': case 'websocket': case 'grpc':
    case 'database': case 'network': case 'appium': case 'kafka':
      return normalized
    default:
      return undefined
  }
}

/** What a switch to a protocol seeds into a script with no actions and no block of its own. */
function seededProtocolState(protocol: string | undefined): ScriptDefinition {
  return applyProtocolDefaults({ name: '', version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [] }, protocol || 'http').script
}

/**
 * Whether a script's only step is the one a protocol switch seeded, still as
 * seeded: a new draft keeps its protocol choice open until the author edits
 * or adds a step.
 */
export function isUntouchedProtocolSeed(script: Pick<ScriptDefinition, 'protocol' | 'actions' | 'init' | 'teardown'>): boolean {
  if ((script.init?.length || 0) > 0 || (script.teardown?.length || 0) > 0 || script.actions.length !== 1) return false
  const seed = seededProtocolState(script.protocol).actions
  return seed.length === 1 && JSON.stringify(seed[0]) === JSON.stringify(script.actions[0])
}

function applyProtocolDefaults(script: ScriptDefinition, protocol: string): ScriptProtocolTransition {
  const next = structuredClone(script)
  let selectedFirstAction = false
  next.protocol = protocol
  next.config = next.config || { base_url: '' }

  if (protocol === 'soap') {
    const existingSoap = next.config.soap
    // The API always serializes soap: { fault_handling: {} }, so presence of the
    // block says nothing. A script switching to soap gets the explicit true new
    // SOAP drafts get; a script already soap keeps an omitted value (runtime default).
    const stampFailOnFault = script.protocol !== 'soap' && existingSoap?.fault_handling?.fail_on_fault === undefined
    next.config.soap = {
      version: existingSoap?.version || '1.1',
      namespaces: Object.keys(existingSoap?.namespaces || {}).length > 0
        ? existingSoap?.namespaces
        : { soapenv: defaultSOAPEnvelopeNamespace(existingSoap?.version || '1.1') },
      ws_security: existingSoap?.ws_security,
      fault_handling: stampFailOnFault
        ? { ...(existingSoap?.fault_handling || {}), fail_on_fault: true }
        : existingSoap?.fault_handling,
    }
    if (next.actions.length === 0) {
      next.actions = [emptyActionForProtocol(protocol, 'SOAP_Request')]
      selectedFirstAction = true
    }
  }

  if (protocol === 'java_http') {
    next.config.java_http = {
      codec: next.config.java_http?.codec || 'java_serialized_object_base64',
      helper_mode: next.config.java_http?.helper_mode || 'embedded',
      content_type: next.config.java_http?.content_type || 'application/x-java-serialized-object',
      accept: next.config.java_http?.accept || 'application/x-java-serialized-object',
      body_encoding: next.config.java_http?.body_encoding || 'base64',
      object_schema: next.config.java_http?.object_schema,
      request_mapping: next.config.java_http?.request_mapping,
      response_mapping: next.config.java_http?.response_mapping,
      // Embedded java_http rejects any extractor_type: never seed one; a stored
      // value is carried so the editor's unsupported-value notice explains it.
      ...(next.config.java_http?.extractor_type ? { extractor_type: next.config.java_http.extractor_type } : {}),
      preserve_binary_result: next.config.java_http?.preserve_binary_result ?? true,
    }
    if (next.actions.length === 0) {
      next.actions = [emptyActionForProtocol(protocol, 'Java_HTTP_Request')]
      selectedFirstAction = true
    }
  }

  if (jmsProviderForProtocol(protocol)) {
    next.config.jms = jmsConfigForProtocol(protocol, next.config.jms || {}) || undefined
    if (next.actions.length === 0) {
      next.actions = [emptyActionForProtocol(protocol, 'Publish_Message')]
      selectedFirstAction = true
    }
  }

  if (protocol === 'eventhubs') {
    // Spread first: an imported capture already carries namespace / event_hub /
    // connection_string and none of them may be dropped by the protocol switch.
    // auth_type and start_position are deliberately left unset — empty means
    // auto-detect (SAS when a connection string is present, AAD otherwise) and
    // "latest", so seeding them would pin a mode the user never chose.
    next.config.eventhubs = {
      ...next.config.eventhubs,
      consumer_group: next.config.eventhubs?.consumer_group || '$Default',
      timeout_ms: next.config.eventhubs?.timeout_ms ?? 5000,
      // A non-mock draft cannot validate until a namespace or connection string
      // exists, so new scripts start in the in-memory shakeout broker.
      mock: next.config.eventhubs?.mock ?? true,
    }
    if (next.actions.length === 0) {
      next.actions = [emptyActionForProtocol(protocol, 'Publish_Event')]
      selectedFirstAction = true
    }
  }

  if (protocol === 'websocket') {
    // The block the script already carries (callback interval included) is kept.
    next.config.websocket = {
      ...next.config.websocket,
      read_timeout_ms: next.config.websocket?.read_timeout_ms ?? 30000,
      write_timeout_ms: next.config.websocket?.write_timeout_ms ?? 10000,
      max_message_size: next.config.websocket?.max_message_size ?? 1048576,
      subprotocol: next.config.websocket?.subprotocol || '',
      origin: next.config.websocket?.origin || '',
      compression: next.config.websocket?.compression ?? false,
      reconnect: next.config.websocket?.reconnect ?? true,
    }
    if (next.actions.length === 0) {
      next.actions = [emptyActionForProtocol(protocol, 'Connect_WebSocket')]
      selectedFirstAction = true
    }
  }

  if (protocol === 'kafka') {
    // The same defaults and first step as a new Kafka draft, over the block the
    // script already carries.
    const draft = createKafkaDraft()
    next.config.kafka = { ...draft.config.kafka, ...next.config.kafka }
    if (next.actions.length === 0) {
      next.actions = [structuredClone(draft.actions[0])]
      selectedFirstAction = true
    }
  }

  if (protocol === 'grpc') {
    // The block the script already carries (proto files included) is kept; an
    // unset receive limit stays unset so the adapter's 8 MiB default applies.
    next.config.grpc = {
      ...next.config.grpc,
      use_reflection: next.config.grpc?.use_reflection ?? true,
      plain_text: next.config.grpc?.plain_text ?? false,
      timeout_ms: next.config.grpc?.timeout_ms ?? 30000,
      metadata: next.config.grpc?.metadata || {},
      authority: next.config.grpc?.authority || '',
    }
    if (next.actions.length === 0) {
      next.actions = [emptyActionForProtocol(protocol, 'Unary_Call')]
      selectedFirstAction = true
    }
  }

  if (protocol === 'database') {
    next.config.database = {
      driver: next.config.database?.driver || 'sqlite',
      dsn: next.config.database?.dsn || ':memory:',
      dsn_secret: next.config.database?.dsn_secret || '',
      query_timeout_ms: next.config.database?.query_timeout_ms ?? 30000,
      max_open_conns: next.config.database?.max_open_conns ?? 1,
      max_idle_conns: next.config.database?.max_idle_conns,
      conn_max_lifetime_ms: next.config.database?.conn_max_lifetime_ms,
      max_rows: next.config.database?.max_rows ?? 100,
      read_only: next.config.database?.read_only ?? true,
      rollback_on_teardown: next.config.database?.rollback_on_teardown ?? true,
    }
    if (next.actions.length === 0) {
      next.actions = [emptyActionForProtocol(protocol, 'Query_Database')]
      selectedFirstAction = true
    }
  }

  if (protocol === 'network') {
    next.config.network = {
      subprotocol: next.config.network?.subprotocol || 'tcp',
      host: next.config.network?.host || 'localhost',
      address: next.config.network?.address || '',
      port: next.config.network?.port ?? 80,
      timeout_ms: next.config.network?.timeout_ms ?? 30000,
      tls: next.config.network?.tls ?? false,
      username: next.config.network?.username || '',
      password: next.config.network?.password || '',
      from: next.config.network?.from || '',
      to: next.config.network?.to || [],
      base_dn: next.config.network?.base_dn || '',
    }
    if (next.actions.length === 0) {
      next.actions = [emptyActionForProtocol(protocol, 'Network_Health')]
      selectedFirstAction = true
    }
  }

  if (protocol === 'appium') {
    next.config.appium = {
      server_url: next.config.appium?.server_url || 'http://127.0.0.1:4723',
      capabilities: next.config.appium?.capabilities || { platformName: 'iOS', 'appium:automationName': 'XCUITest' },
      session_timeout_ms: next.config.appium?.session_timeout_ms,
      element_timeout_ms: next.config.appium?.element_timeout_ms,
    }
    if (next.actions.length === 0) {
      next.actions = [emptyActionForProtocol(protocol, 'Tap')]
      selectedFirstAction = true
    }
  }

  if (protocol === 'browser' && next.actions.length === 0) {
    next.actions = [emptyActionForProtocol(protocol, 'Navigate')]
    selectedFirstAction = true
  }

  return { script: next, selectedFirstAction }
}

export const MAX_SCRIPT_TRANSACTION_SLA_RULES = 128

export const SCRIPT_TRANSACTION_SLA_PHASE_OPTIONS: ReadonlyArray<{
  value: '' | NonNullable<TransactionSLARule['phase']>
  label: string
}> = [
  { value: '', label: 'All phases (total duration)' },
  { value: 'dns', label: 'DNS' },
  { value: 'connect', label: 'Connect' },
  { value: 'tls', label: 'TLS' },
  { value: 'server', label: 'Server (TTFB − setup)' },
  { value: 'download', label: 'Download' },
]

export const SCRIPT_TRANSACTION_SLA_DURATION_METRICS: ReadonlyArray<{
  value: TransactionSLARule['metric']
  label: string
}> = [
  { value: 'p95_duration_ms', label: 'P95 duration (ms)' },
  { value: 'p99_duration_ms', label: 'P99 duration (ms)' },
  { value: 'p90_duration_ms', label: 'P90 duration (ms)' },
  { value: 'average_duration_ms', label: 'Average duration (ms)' },
  { value: 'min_duration_ms', label: 'Min duration (ms)' },
  { value: 'max_duration_ms', label: 'Max duration (ms)' },
]

export const SCRIPT_TRANSACTION_SLA_NON_PHASE_METRICS: ReadonlyArray<{
  value: TransactionSLARule['metric']
  label: string
}> = [
  { value: 'error_rate_pct', label: 'Error rate (%)' },
  { value: 'error_count', label: 'Error count' },
  { value: 'tps', label: 'Throughput (TPS)' },
  { value: 'minimum_count', label: 'Minimum count' },
]

export const SCRIPT_TRANSACTION_SLA_COMPARATOR_OPTIONS: ReadonlyArray<{
  value: TransactionSLARule['comparator']
  label: string
}> = [
  { value: 'lte', label: '<=' },
  { value: 'lt', label: '<' },
  { value: 'gte', label: '>=' },
  { value: 'gt', label: '>' },
  { value: 'eq', label: '=' },
  { value: 'neq', label: '!=' },
]

export const SCRIPT_TRANSACTION_SLA_SEVERITY_OPTIONS: ReadonlyArray<{
  value: NonNullable<TransactionSLARule['severity']>
  label: string
}> = [
  { value: 'fail', label: 'Fail run' },
  { value: 'warning', label: 'Warning' },
]

export function isTransactionSLADurationMetric(metric: string): boolean {
  return SCRIPT_TRANSACTION_SLA_DURATION_METRICS.some(option => option.value === metric)
}

export const GROUPED_TRANSACTION_TAG_DISABLED_REASON =
  'Grouped steps report under the script’s iteration transaction and emit no sample of their own; use Timed span instead.'

export type ScriptTransactionEntryKind =
  | 'marker'
  | 'set'
  | 'sequence'
  | 'sequence_child_tag'
  | 'auto_action'
  | 'auto_iteration'
  | 'grouped_tag'

export interface ScriptTransactionEntry {
  name: string
  kind: ScriptTransactionEntryKind
  emits: boolean
  reason?: string
}

const LEGACY_ACTION_TYPE_PREFIX = 'loadrunner_'

function canonicalActionType(actionType: string | undefined): string {
  const normalized = (actionType || '').trim().toLowerCase()
  if (normalized.startsWith(LEGACY_ACTION_TYPE_PREFIX)) {
    return `source_${normalized.slice(LEGACY_ACTION_TYPE_PREFIX.length)}`
  }
  return normalized
}

const ENGINE_OR_MARKER_ACTION_TYPES = new Set([
  'source_verification',
  'control_parallel',
  'control_switch',
  'control_if',
  'control_loop',
  'control_break',
  'control_continue',
  'rendezvous',
  'cookie_clear',
  'cookie_set',
  'http_async_start',
  'http_async_stop',
  'http_sync',
  'cache_clear',
  'http_connections_close',
  'error_message',
  'live_table',
  'native_javascript',
  'source_message',
  'source_runtime',
  'source_transaction',
  'source_timer',
  'source_metric',
  'source_parameter',
  'source_json',
  'source_xml',
  'source_database',
  'source_secret',
  'source_external',
  'source_review',
  'custom_call',
  'review_required',
  'transaction',
  'think_time',
  'set_variable',
  'wait',
  'sync',
  'log',
])

function isEngineControlOrMarkerAction(canonical: string): boolean {
  return ENGINE_OR_MARKER_ACTION_TYPES.has(canonical)
}

function actionSourceTransactionFunction(action: ScriptActionDefinition): string {
  const params = action.params as Record<string, unknown> | undefined
  const raw =
    (typeof params?.function === 'string' && params.function.trim())
    || (typeof action.metadata?.source_function === 'string' ? action.metadata.source_function : '')
  const fn = raw.trim().toLowerCase()
  if (fn === 'source_transaction') {
    return (action.name || '').trim().toLowerCase().startsWith('end ')
      ? 'lr_end_transaction'
      : 'lr_start_transaction'
  }
  return fn
}

function actionSourceTransactionArgs(action: ScriptActionDefinition): string[] {
  const params = action.params as Record<string, unknown> | undefined
  if (!Array.isArray(params?.args)) return []
  return params.args.map(item => (typeof item === 'string' ? item : ''))
}

function httpSequenceExecutionMode(action: ScriptActionDefinition): 'sequential' | 'concurrent' | 'invalid' {
  const params = action.params as Record<string, unknown> | undefined
  if (!params || !('execution_mode' in params) || params.execution_mode === undefined) {
    return 'sequential'
  }
  if (params.execution_mode === 'sequential' || params.execution_mode === 'concurrent') {
    return params.execution_mode
  }
  return 'invalid'
}

function httpSequenceRawRequests(action: ScriptActionDefinition): ScriptActionDefinition[] {
  const params = action.params as Record<string, unknown> | undefined
  if (!Array.isArray(params?.requests)) return []
  return params.requests.filter(
    (item): item is ScriptActionDefinition => Boolean(item && typeof item === 'object'),
  )
}

function httpSequenceRequestTransactions(action: ScriptActionDefinition): string[] {
  if (httpSequenceExecutionMode(action) !== 'concurrent') return []
  const requests = httpSequenceRawRequests(action)
  if (requests.length === 0) return []
  const names: string[] = []
  for (const child of requests) {
    const raw = (child.metadata as Record<string, unknown> | undefined)?.source_request_transaction
    if (typeof raw !== 'string' || !raw.trim()) {
      return []
    }
    names.push(raw.trim())
  }
  return names
}

function httpSequenceRecordsTransaction(action: ScriptActionDefinition): boolean {
  const transparent = Boolean((action.metadata as Record<string, unknown> | undefined)?.transparent_request_group)
  if (!transparent) return true
  const mode = httpSequenceExecutionMode(action)
  return mode === 'invalid' || mode !== 'concurrent'
}

function actionPlainTransactionTag(action: ScriptActionDefinition): string {
  const meta = action.metadata as Record<string, unknown> | undefined
  if (!meta) return ''
  for (const key of ['source_transaction', 'loadrunner_transaction', 'transaction'] as const) {
    const raw = meta[key]
    if (typeof raw === 'string' && raw.trim()) {
      return raw.trim()
    }
  }
  return ''
}

function collectNestedActionBranches(action: ScriptActionDefinition): ScriptActionDefinition[][] {
  const control = action.control as {
    steps?: ScriptActionDefinition[]
    else?: ScriptActionDefinition[]
    cases?: Array<{ steps?: ScriptActionDefinition[] }>
    default?: ScriptActionDefinition[]
    branches?: Array<{ steps?: ScriptActionDefinition[] }>
  } | undefined
  if (!control) return []
  const branches: ScriptActionDefinition[][] = []
  if (Array.isArray(control.steps)) branches.push(control.steps)
  if (Array.isArray(control.else)) branches.push(control.else)
  if (Array.isArray(control.cases)) {
    for (const item of control.cases) {
      if (Array.isArray(item?.steps)) branches.push(item.steps)
    }
  }
  if (Array.isArray(control.default)) branches.push(control.default)
  if (Array.isArray(control.branches)) {
    for (const item of control.branches) {
      if (Array.isArray(item?.steps)) branches.push(item.steps)
    }
  }
  return branches
}

/**
 * Walk `script` in discovery order and return every named transaction together
 * with whether the runtime emits a BusinessTransaction metric sample for it.
 * Mirrors `dsl.CollectScriptTransactionNames` in `pkg/dsl/transaction_names.go`.
 */
export function collectScriptTransactionEntries(
  script: Pick<ScriptDefinition, 'init' | 'actions' | 'teardown'> & {
    name?: string
    config?: Pick<ScriptConfig, 'run_logic'>
  },
): ScriptTransactionEntry[] {
  const out: ScriptTransactionEntry[] = []
  const seenEmit = new Set<string>()
  const seenNonEmit = new Set<string>()

  const addEmit = (raw: unknown, kind: ScriptTransactionEntryKind) => {
    if (typeof raw !== 'string') return
    const name = raw.trim()
    if (!name) return
    const key = name.toLowerCase()
    if (seenEmit.has(key)) return
    seenEmit.add(key)
    out.push({ name, kind, emits: true })
  }

  const addNonEmit = (raw: string) => {
    const name = raw.trim()
    if (!name) return
    const key = name.toLowerCase()
    if (seenEmit.has(key) || seenNonEmit.has(key)) return
    seenNonEmit.add(key)
    out.push({
      name,
      kind: 'grouped_tag',
      emits: false,
      reason: GROUPED_TRANSACTION_TAG_DISABLED_REASON,
    })
  }

  const autoMode = (script.config?.run_logic?.auto_transactions || '').trim().toLowerCase()
  const perAction = autoMode === 'per_action'
  let hasExplicit = false

  const visit = (actions: ScriptActionDefinition[] | undefined, inActionsPhase: boolean) => {
    for (const action of actions || []) {
      const canonical = canonicalActionType(action.type)
      switch (canonical) {
        case 'source_transaction': {
          const fn = actionSourceTransactionFunction(action)
          const args = actionSourceTransactionArgs(action)
          if (
            fn === 'lr_start_transaction'
            || fn === 'lr_start_sub_transaction'
            || fn === 'lr_end_transaction'
            || fn === 'lr_end_sub_transaction'
            || fn === 'lr_end_sub_trans'
          ) {
            const candidate = (args[0] || '').trim() || (action.name || '').trim()
            if (candidate) {
              hasExplicit = true
              addEmit(candidate, 'marker')
            }
          } else if (fn === 'lr_set_transaction') {
            const candidate = (args[0] || '').trim()
            if (candidate) {
              hasExplicit = true
              addEmit(candidate, 'set')
            }
          }
          break
        }
        case 'transaction': {
          const name = (action.name || '').trim()
          if (name) {
            hasExplicit = true
            addEmit(name, 'marker')
          }
          break
        }
        case 'java_vuser_run': {
          if ((action.metadata as Record<string, unknown> | undefined)?.emits_business_transactions === true) {
            hasExplicit = true
          }
          break
        }
        case 'http_sequence': {
          const childNames = httpSequenceRequestTransactions(action)
          if (childNames.length > 0) {
            hasExplicit = true
            for (const childName of childNames) {
              addEmit(childName, 'sequence_child_tag')
            }
          } else if (httpSequenceRecordsTransaction(action)) {
            hasExplicit = true
            addEmit(action.name || '', 'sequence')
          } else if (perAction && inActionsPhase) {
            for (const child of httpSequenceRawRequests(action)) {
              const childName = (child.name || '').trim() || (child.type || '').trim()
              addEmit(childName, 'auto_action')
            }
          }
          break
        }
        case 'control_if':
        case 'control_loop':
        case 'control_switch':
        case 'control_parallel':
        case 'control_break':
        case 'control_continue': {
          for (const branch of collectNestedActionBranches(action)) {
            visit(branch, inActionsPhase)
          }
          continue
        }
        default: {
          const tag = actionPlainTransactionTag(action)
          if (tag) {
            addNonEmit(tag)
          }
          if (perAction && inActionsPhase && !isEngineControlOrMarkerAction(canonical)) {
            const name = (action.name || '').trim() || (action.type || '').trim()
            addEmit(name, 'auto_action')
          }
          break
        }
      }
      for (const branch of collectNestedActionBranches(action)) {
        visit(branch, inActionsPhase)
      }
    }
  }

  visit(script.init, false)
  visit(script.actions, true)
  visit(script.teardown, false)

  if (
    (script.actions?.length || 0) > 0
    && (autoMode === 'per_iteration' || ((autoMode === '' || autoMode === 'none') && !hasExplicit))
  ) {
    const iterName = (script.name || '').trim() || 'script_iteration'
    addEmit(iterName, 'auto_iteration')
  }

  return out
}

export function collectScriptTransactionNames(
  script: Pick<ScriptDefinition, 'init' | 'actions' | 'teardown'> & {
    name?: string
    config?: Pick<ScriptConfig, 'run_logic'>
  },
): string[] {
  return collectScriptTransactionEntries(script)
    .filter(entry => entry.emits)
    .map(entry => entry.name)
}

/** Split a comma-separated list into trimmed, non-empty tokens. */
export function parseCommaList(raw: string): string[] {
  return raw.split(',').map(token => token.trim()).filter(Boolean)
}

function runBlockChildIsEditableAction(child: RunLogicChild): boolean {
  // The engine runs child.block before child.action, so only plain action
  // children belong to the editable text list.
  return !child.block && Boolean(child.action)
}

/**
 * Text shown in a run block's actions input: "Action" or "Action:weight". A
 * percentage block shows a child with no positive weight as "Action:0": the
 * engine counts a missing or non-positive weight as 0% (the server omits a
 * zero RunLogicChild.Weight, so a saved or imported 0% child arrives with no
 * weight), the child is never picked, and hiding the 0 would make a later
 * edit of the text store it as 100%.
 */
export function formatRunBlockActions(children: RunLogicChild[] | undefined, mode?: RunLogicBlock['mode']): string {
  return (children || [])
    .filter(runBlockChildIsEditableAction)
    .map(child =>
      child.weight !== undefined && child.weight > 0
        ? `${child.action}:${child.weight}`
        : mode === 'percentage'
          ? `${child.action}:0`
          : child.action,
    )
    .join(', ')
}

/**
 * The weight stored for a typed run block weight. RunLogicChild.Weight is a
 * Go int, so the weight is a safe integer: a fraction is truncated
 * ("Login:1.5" stores 1), and a non-number or a non-finite value
 * ("Login:1e999") stores 1. A percentage block accepts 0% (the DSL only needs
 * the block total above zero), so there a negative stores 0; in other modes
 * zero or a negative stores 1.
 */
export function parseRunBlockWeight(rawWeight: string, mode?: RunLogicBlock['mode']): number {
  const n = Math.trunc(Number(rawWeight))
  const min = mode === 'percentage' ? 0 : 1
  return Number.isFinite(n) ? Math.min(Number.MAX_SAFE_INTEGER, Math.max(min, n)) : 1
}

/**
 * The pacing arrival seed stored for typed text. PacingConfig.Seed is a Go
 * *int64 and the value travels as a JSON number, so the seed is a safe
 * integer: a fraction is truncated, and a value beyond
 * Number.MAX_SAFE_INTEGER either way (1e20 would not unmarshal into an int64;
 * 9007199254740993 would silently round to another seed) is clamped to it.
 * Empty or non-numeric text leaves the seed unset (random each run).
 */
export function parseArrivalSeed(raw: string): number | undefined {
  if (raw.trim() === '') return undefined
  const n = Math.trunc(Number(raw))
  if (!Number.isFinite(n)) return undefined
  return Math.min(Number.MAX_SAFE_INTEGER, Math.max(-Number.MAX_SAFE_INTEGER, n))
}

/**
 * True when every weight typed in a run block's actions text is the weight
 * rebuildRunBlockChildren stores for it: "Login:0", "Login:-3", "Login:1.5"
 * or "Login:abc" store a different integer weight, so the input must show
 * the stored weight rather than the typed one. An empty weight (a trailing
 * ":") is still being typed.
 */
export function runBlockActionsWeightsSurviveParsing(raw: string, mode?: RunLogicBlock['mode']): boolean {
  return parseCommaList(raw).every(token => {
    const colonIdx = token.indexOf(':')
    if (colonIdx < 0) return true
    const rawWeight = token.slice(colonIdx + 1).trim()
    return rawWeight === '' || String(parseRunBlockWeight(rawWeight, mode)) === rawWeight
  })
}

/**
 * Rebuild a run block's children from the edited actions text. Nested block
 * children (and any other non-action child) are not part of the text, so each
 * keeps its place next to the action it followed (or preceded) in the stored
 * order: sequential blocks run children in array order, and moving a nested
 * block would change the iteration order.
 */
export function rebuildRunBlockChildren(
  children: RunLogicChild[] | undefined,
  raw: string,
  mode: RunLogicBlock['mode'],
): RunLogicChild[] {
  const prior = children || []
  const priorActions = prior.filter(runBlockChildIsEditableAction)
  const parsed: RunLogicChild[] = parseCommaList(raw)
    .map(token => {
      const colonIdx = token.indexOf(':')
      const action = (colonIdx >= 0 ? token.slice(0, colonIdx) : token).trim()
      const rawWeight = colonIdx >= 0 ? token.slice(colonIdx + 1).trim() : ''
      const existing = priorActions.find(child => child.action === action)
      // A trailing ":" is a weight being edited, so the stored weight stays
      // until digits follow. A bare name means the author removed the weight:
      // keeping it would leave a stored weight the input no longer shows. A
      // stored 0% in a percentage block is kept either way: defaulting it to
      // 100 would start running a child the import never picked. The engine
      // counts a missing or non-positive weight as 0%, and the server omits a
      // zero weight, so an existing child with no positive weight is 0%; only
      // a name new to the block defaults to 100.
      const keptZeroPercent =
        mode === 'percentage' && existing !== undefined && !(existing.weight !== undefined && existing.weight > 0)
      const keepExisting = !keptZeroPercent && colonIdx >= 0 && existing?.weight !== undefined && existing.weight > 0
      const weight =
        rawWeight !== ''
          ? parseRunBlockWeight(rawWeight, mode)
          : keptZeroPercent
            ? 0
            : keepExisting
            ? existing!.weight
            : mode === 'percentage'
              ? 100
              : undefined
      return weight !== undefined ? { action, weight } : { action }
    })
    .filter(child => child.action)

  // Locate the n-th occurrence of an action name in the parsed list.
  const findOccurrence = (name: string, occurrence: number): number => {
    let seen = 0
    for (let i = 0; i < parsed.length; i++) {
      if (parsed[i].action === name) {
        if (seen === occurrence) return i
        seen++
      }
    }
    return -1
  }
  const occurrenceOf = (index: number): { name: string; occurrence: number } => {
    const name = prior[index].action as string
    let occurrence = 0
    for (let i = 0; i < index; i++) {
      if (runBlockChildIsEditableAction(prior[i]) && prior[i].action === name) occurrence++
    }
    return { name, occurrence }
  }

  // insertAt[k] holds the fixed children that go before parsed[k] (k ===
  // parsed.length means after the last action).
  const insertAt = new Map<number, RunLogicChild[]>()
  let minPosition = 0
  let actionsBefore = 0
  prior.forEach((child, index) => {
    if (runBlockChildIsEditableAction(child)) {
      actionsBefore++
      return
    }
    let prevIndex = -1
    for (let i = index - 1; i >= 0; i--) {
      if (runBlockChildIsEditableAction(prior[i])) { prevIndex = i; break }
    }
    let nextIndex = -1
    for (let i = index + 1; i < prior.length; i++) {
      if (runBlockChildIsEditableAction(prior[i])) { nextIndex = i; break }
    }
    let position = -1
    if (prevIndex < 0) {
      position = 0
    } else {
      const prev = occurrenceOf(prevIndex)
      const found = findOccurrence(prev.name, prev.occurrence)
      if (found >= 0) position = found + 1
    }
    if (position < 0 && nextIndex >= 0) {
      const next = occurrenceOf(nextIndex)
      const found = findOccurrence(next.name, next.occurrence)
      if (found >= 0) position = found
    }
    if (position < 0) position = Math.min(actionsBefore, parsed.length)
    position = Math.max(position, minPosition)
    minPosition = position
    insertAt.set(position, [...(insertAt.get(position) || []), child])
  })

  const result: RunLogicChild[] = []
  for (let k = 0; k <= parsed.length; k++) {
    result.push(...(insertAt.get(k) || []))
    if (k < parsed.length) result.push(parsed[k])
  }
  return result
}

function actionIsLLM(action: ScriptActionDefinition): boolean {
  if ((action.type || '').trim().toLowerCase() === 'llm_request') return true
  const params = action.params as Record<string, unknown> | undefined
  if (!params) return false
  const llm = params.llm
  if (llm === true) return true
  if (typeof llm === 'string' && ['true', '1', 'yes'].includes(llm.trim().toLowerCase())) return true
  return 'llm_dialect' in params || 'stream_profile' in params
}

/**
 * Mirrors protocol.IsLLMAction: config.pacing.quota throttles only these
 * actions (llm_request steps and HTTP steps that opt in with params.llm,
 * params.llm_dialect or params.stream_profile), whatever pacing.type is.
 */
export function scriptHasLLMActions(
  script: Pick<ScriptDefinition, 'init' | 'actions' | 'teardown'>,
): boolean {
  const visit = (actions?: ScriptActionDefinition[]): boolean =>
    (actions || []).some(action => {
      if (actionIsLLM(action)) return true
      const kind = outlineContainerKind(action)
      if (kind) return visit(containerChildSteps(action, kind).map(step => step.action))
      return visit(action.control?.steps) || visit(action.control?.else)
    })
  return visit(script.init) || visit(script.actions) || visit(script.teardown)
}
