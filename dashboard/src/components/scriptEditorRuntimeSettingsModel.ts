import type {
  RuntimeSettingsFinding,
  RuntimeSettingsReview,
} from '../types/runtimeSettings'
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
  actionTransactionMarker,
  actionTransactionName,
  containerChildSteps,
  debugContainerKind,
} from './scriptEditorWorkbench'
import { createKafkaDraft } from './scriptDraftFactories'
import { formatMillisecondsAsSecondsLabel } from './runtimeTiming'
import { effectiveHttpProxyMode } from './proxyCredentialSecrets'
import {
  EMPTY_ACTION,
  EMPTY_BROWSER_ACTION,
  EMPTY_DATABASE_ACTION,
  EMPTY_GRPC_ACTION,
  EMPTY_APPIUM_ACTION,
  EMPTY_JMS_ACTION,
  EMPTY_NETWORK_ACTION,
  EMPTY_SOAP_ACTION,
  EMPTY_WEBSOCKET_ACTION,
} from './scriptActionTemplates'

export const SCRIPT_PROTOCOL_OPTIONS = [
  // No 'https' choice: the engine registers no https protocol (TLS comes from
  // the base URL's scheme), so an https script could not run.
  { value: 'http', label: 'HTTP API' },
  { value: 'java_http', label: 'Java over HTTP' },
  { value: 'soap', label: 'Web services (SOAP)' },
  { value: 'websocket', label: 'WebSocket' },
  { value: 'grpc', label: 'gRPC' },
  { value: 'database', label: 'Database' },
  { value: 'network', label: 'Network' },
  { value: 'browser', label: 'Web/HTML Browser' },
  { value: 'jms-solace', label: 'JMS Solace' },
  { value: 'jms-servicebus', label: 'JMS Azure Service Bus' },
  { value: 'jms-ibmmq', label: 'JMS IBM MQ' },
  { value: 'kafka', label: 'Kafka' },
  { value: 'eventhubs', label: 'Azure Event Hubs' },
  { value: 'appium', label: 'Mobile device (Appium)' },
] as const

export const RUNTIME_SETTINGS_SECTION_IDS = [
  'script_config',
  'think',
  'pacing',
  'runlogic',
  'errors',
  'jms',
  'kafka',
  'eventhubs',
  'websocket',
  'grpc',
  'database',
  'network',
  'appium',
  'http',
  'browser_emulation',
  'soap',
  'java_http',
  'java_vuser',
  'web_runtime',
  'log',
  'imported_source',
] as const

export type RuntimeSettingsSectionId = typeof RUNTIME_SETTINGS_SECTION_IDS[number]

export const HTTP_TRANSPORT_TAB_OPTIONS = [
  { id: 'request_defaults', label: 'Request defaults' },
  { id: 'session_cache', label: 'Session & cache' },
  { id: 'connection', label: 'Connection' },
  { id: 'timeouts', label: 'Timeouts' },
  { id: 'tls', label: 'TLS / SSL' },
  { id: 'proxy', label: 'Proxy' },
  { id: 'authentication', label: 'Authentication' },
  { id: 'browser', label: 'Browser (Playwright)' },
] as const

export type HTTPTransportTabId = typeof HTTP_TRANSPORT_TAB_OPTIONS[number]['id']

/**
 * The heading of each HTTP transport panel where a canonical group shows it
 * as a sub-section beside the group's other settings.
 */
export const HTTP_TRANSPORT_PANEL_HEADINGS: Readonly<Record<HTTPTransportTabId, string>> = {
  request_defaults: 'HTTP request defaults',
  session_cache: 'HTTP session and cache',
  connection: 'HTTP connection',
  timeouts: 'HTTP timeouts',
  tls: 'HTTP TLS',
  proxy: 'HTTP proxy',
  authentication: 'HTTP authentication',
  browser: 'Browser (Playwright)',
}

export interface RuntimeProtocolCapabilities {
  appium: boolean
  browser: boolean
  browserEmulation: boolean
  database: boolean
  eventHubs: boolean
  grpc: boolean
  http: boolean
  httpTransport: boolean
  javaHttp: boolean
  javaVuser: boolean
  jms: boolean
  kafka: boolean
  network: boolean
  requiresBaseURL: boolean
  soap: boolean
  webSocket: boolean
  /** WebSocket runtime settings apply: a WebSocket script, or an HTTP script
   *  whose ws_* steps run on config.websocket. */
  webSocketSettings: boolean
}

export interface RuntimeProtocolContext {
  /** The script has ws_* steps (see scriptUsesWebSocketSteps). */
  webSocketSteps?: boolean
}

export interface ScriptRuntimeSummary {
  httpProxyMode: string
  httpProxySummary: string
  logLevelLabel: string
  runLogicLabel: string
  thinkTimeLabel: string
}

export interface RuntimeReviewSummary {
  blocking: RuntimeSettingsFinding[]
  findings: RuntimeSettingsFinding[]
  status: string
  summary: string
  warnings: string[]
}

export function getRuntimeProtocolCapabilities(protocol: string, context: RuntimeProtocolContext = {}): RuntimeProtocolCapabilities {
  const normalized = protocol.trim().toLowerCase()
  const browser = normalized === 'browser'
  const http = normalized === 'http' || normalized === 'http/1.1' || normalized === 'http/2' || normalized === 'http/3'
  const javaHttp = normalized === 'java_http'
  const javaVuser = normalized === 'java_vuser'
  const soap = normalized === 'soap'
  const database = normalized === 'database'
  const jms = normalized.startsWith('jms')
  const kafka = normalized === 'kafka'
  const eventHubs = normalized === 'eventhubs'
  const network = normalized === 'network'
  const appium = normalized === 'appium'
  const httpTransport = http || normalized === 'https' || javaHttp || soap || browser
  return {
    appium,
    browser,
    // Browser emulation drives the HTTP replay engine; the browser protocol's
    // emulation home stays the browser sub-tab (config.browser).
    browserEmulation: httpTransport && !browser,
    database,
    eventHubs,
    grpc: normalized === 'grpc',
    http,
    httpTransport,
    javaHttp,
    javaVuser,
    jms,
    kafka,
    network,
    requiresBaseURL: !jms && !kafka && !database && !network && !javaVuser && !appium,
    soap,
    webSocket: normalized === 'websocket',
    webSocketSettings: normalized === 'websocket' || (http && Boolean(context.webSocketSteps)),
  }
}

export function runtimeSettingsSectionIsAvailable(section: RuntimeSettingsSectionId, protocol: string, context: RuntimeProtocolContext = {}): boolean {
  const capability = getRuntimeProtocolCapabilities(protocol, context)
  switch (section) {
    case 'jms': return capability.jms
    case 'kafka': return capability.kafka
    case 'eventhubs': return capability.eventHubs
    case 'websocket': return capability.webSocketSettings
    case 'grpc': return capability.grpc
    case 'database': return capability.database
    case 'network': return capability.network
    case 'appium': return capability.appium
    case 'http': return capability.httpTransport
    case 'browser_emulation': return capability.browserEmulation
    case 'soap': return capability.soap
    case 'java_http': return capability.javaHttp
    case 'java_vuser': return capability.javaVuser
    // Web HTTP/HTML compatibility settings execute on the shared HTTP
    // transport, so SOAP and Java-over-HTTP scripts edit them too (mirrors the
    // backend fieldApplicableForProtocol).
    case 'web_runtime': return capability.httpTransport
    default: return true
  }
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

// httpTransportTabIsAvailable gates the HTTP Transport sub-tabs per protocol.
// The 'browser' sub-tab edits config.browser.* (Playwright runtime) and is
// shown only for browser-protocol scripts; HTTP-transport scripts use the
// top-level Browser Emulation section instead so no field has two editors.
// A browser script gets only the Playwright tab: the browser takes its proxy,
// credentials, certificates and timeouts from config.browser and never reads
// the HTTP transport panels. The shared settings it does honor (HTTP errors as
// warnings, the new-user cache rows) render inside the Playwright tab.
export function httpTransportTabIsAvailable(tab: HTTPTransportTabId, protocol: string): boolean {
  const browser = getRuntimeProtocolCapabilities(protocol).browser
  return tab === 'browser' ? browser : !browser
}

export function formatBrowserEmulationSummary(emulation?: BrowserEmulationConfig | null): string {
  if (!emulation || !emulation.mode) return 'Engine default'
  if (emulation.mode === 'custom') return 'Custom UA'
  const parts = [emulation.browser_type || 'browser']
  if (emulation.browser_version) parts.push(emulation.browser_version)
  const label = parts.join(' ')
  return emulation.platform ? `${label} · ${emulation.platform}` : label
}

/**
 * Whether a stored script protocol is a legacy HTTP spelling (https, web,
 * web_http) no engine protocol is registered under: the run fails at start,
 * and the script runs once its protocol is http (TLS follows the base URL).
 */
export function isUnrunnableLegacyHTTPProtocol(protocol?: string): boolean {
  const normalized = (protocol || '').trim().toLowerCase()
  return normalized === 'https' || normalized === 'web' || normalized === 'web_http'
}

export function formatScriptProtocolLabel(protocol: string): string {
  if (protocol.trim().toLowerCase() === 'java_vuser') return 'Java VUser'
  return SCRIPT_PROTOCOL_OPTIONS.find(option => option.value === protocol)?.label || protocol.toUpperCase()
}

/**
 * The on-screen name of config.base_url for a protocol: a gRPC script's target,
 * a WebSocket script's URL, else the catalog's "Base URL". Author and the
 * override editors both call it, so one script's field reads alike on each.
 */
export function baseUrlFieldLabel(protocol?: string): string {
  const normalized = (protocol || '').trim().toLowerCase()
  if (normalized === 'grpc') return 'gRPC target'
  if (normalized === 'websocket') return 'WebSocket URL'
  return 'Base URL'
}

export {
  formatMillisecondsAsSecondsLabel,
  formatMillisecondsAsSecondsValue,
  parseSecondsInputAsMilliseconds,
} from './runtimeTiming'

export function buildScriptRuntimeSummary(script: Pick<ScriptDefinition, 'config'>): ScriptRuntimeSummary {
  const httpProxyMode = effectiveHttpProxyMode(script.config)
  const httpProxySummary = httpProxyMode === 'system'
    ? 'System proxy'
    : httpProxyMode === 'pac' ? 'PAC script' : httpProxyMode === 'custom' && script.config.http?.proxy?.url
      ? 'Proxy configured'
      : 'Default'
  const thinkTimeDist = script.config.think_time?.distribution
  const effectiveThinkType =
    script.config.think_time?.type === 'exponential' || thinkTimeDist === 'exponential'
      ? 'exponential'
      : script.config.think_time?.type
  const thinkTimeLabel = script.config.think_time?.ignore
    ? 'Disabled'
    : effectiveThinkType === 'random_percentage'
      ? `${script.config.think_time?.min_percent ?? 0}–${script.config.think_time?.max_percent ?? 0}% of recorded think time`
    : effectiveThinkType === 'recorded'
      ? 'Replay recorded think time'
      : `${effectiveThinkType || 'fixed'} / ${formatMillisecondsAsSecondsLabel(script.config.think_time?.mean_ms)}`
  const runLogic = script.config.run_logic
  const runLogicLabel = runLogic?.global_iterations !== undefined
    ? `${runLogic.global_iterations} shared iterations`
    : runLogic?.max_transactions !== undefined
      ? `${runLogic.max_transactions} max transactions`
      : runLogic?.iterations !== undefined
        ? `${runLogic.iterations} iterations`
        : 'Run until duration'
  return {
    httpProxyMode,
    httpProxySummary,
    logLevelLabel: script.config.log?.level || 'standard',
    runLogicLabel,
    thinkTimeLabel,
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

/** Per-key classification the importer records for every selected cfg/usp key. */
export interface ImportedRuntimeSettingDisposition {
  reason?: string
  status?: string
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
        sectionKeys[key] = {
          reason: typeof record.reason === 'string' ? record.reason : undefined,
          status: typeof record.status === 'string' ? record.status : undefined,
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
    case 'compatibility_only': return 'Compatibility-only'
    case 'non_applicable': return 'Not applicable'
    default: return 'Unclassified'
  }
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

export function summarizeRuntimeSettingsReview(review?: RuntimeSettingsReview | null): RuntimeReviewSummary {
  const findings = review?.findings ? review.findings.map(finding => ({ ...finding })) : []
  const blocking = review?.blocking_findings
    ? review.blocking_findings.map(finding => ({ ...finding }))
    : findings.filter(finding => finding.severity === 'error' || finding.status === 'blocked')
  return {
    blocking,
    findings,
    status: review?.status || (blocking.length > 0 ? 'blocked' : findings.length > 0 ? 'review_required' : 'ready'),
    summary: review?.summary || (blocking.length > 0
      ? `${blocking.length} blocking runtime finding${blocking.length === 1 ? '' : 's'}`
      : findings.length > 0
        ? `${findings.length} runtime finding${findings.length === 1 ? '' : 's'} to review`
        : 'Runtime settings are ready'),
    warnings: [...(review?.warnings || [])],
  }
}

// One projection for ScriptConfig → RuntimeSettingsOverride across every
// surface (it also carries java_vuser, which an older local copy here missed).
export { runtimeOverrideFromScriptConfig } from './runtimeSettingsModel'

export function cloneScriptRuntimeConfig(config: ScriptConfig): ScriptConfig {
  return structuredClone(config)
}

export function resetScriptRuntimeConfig(baseline: ScriptConfig): ScriptConfig {
  return cloneScriptRuntimeConfig(baseline)
}

export function scriptRuntimeConfigIsDirty(current: ScriptConfig, baseline: ScriptConfig): boolean {
  return JSON.stringify(current) !== JSON.stringify(baseline)
}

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
      next.actions = [{ ...structuredClone(EMPTY_SOAP_ACTION), name: 'SOAP_Request' }]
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
      next.actions = [{ ...structuredClone(EMPTY_ACTION), name: 'Java_HTTP_Request', type: 'POST', method: 'POST' }]
      selectedFirstAction = true
    }
  }

  if (jmsProviderForProtocol(protocol)) {
    next.config.jms = jmsConfigForProtocol(protocol, next.config.jms || {}) || undefined
    if (next.actions.length === 0) {
      next.actions = [{ ...structuredClone(EMPTY_JMS_ACTION), name: 'Publish_Message' }]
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
      next.actions = [{
        ...structuredClone(EMPTY_ACTION),
        name: 'Publish_Event',
        type: 'eventhubs_produce',
        params: {},
        metadata: {},
      }]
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
      next.actions = [{ ...structuredClone(EMPTY_WEBSOCKET_ACTION), name: 'Connect_WebSocket' }]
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
      next.actions = [{ ...structuredClone(EMPTY_GRPC_ACTION), name: 'Unary_Call' }]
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
      next.actions = [{ ...structuredClone(EMPTY_DATABASE_ACTION), name: 'Query_Database' }]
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
      next.actions = [{ ...structuredClone(EMPTY_NETWORK_ACTION), name: 'Network_Health' }]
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
      next.actions = [{ ...structuredClone(EMPTY_APPIUM_ACTION), name: 'Tap' }]
      selectedFirstAction = true
    }
  }

  if (protocol === 'browser' && next.actions.length === 0) {
    next.actions = [{ ...structuredClone(EMPTY_BROWSER_ACTION), name: 'Navigate' }]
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

export function collectScriptTransactionNames(
  script: Pick<ScriptDefinition, 'init' | 'actions' | 'teardown'>,
): string[] {
  const seen = new Set<string>()
  const add = (value: unknown) => {
    if (typeof value !== 'string') return
    const trimmed = value.trim()
    if (trimmed) seen.add(trimmed)
  }
  const visit = (actions?: ScriptActionDefinition[]) => {
    for (const action of actions || []) {
      add(actionTransactionName(action))
      add(action.metadata?.transaction)
      const marker = actionTransactionMarker(action)
      if (marker?.role === 'start') {
        add(marker.name)
      } else if ((action.type || '').toLowerCase() === 'source_transaction') {
        const fn = String(action.params?.function || action.metadata?.source_function || '').toLowerCase()
        if (fn.includes('start')) {
          const args = Array.isArray(action.params?.args) ? action.params.args : []
          add(typeof args[0] === 'string' && args[0].trim() ? args[0] : action.name)
        }
      }
      const kind = debugContainerKind(action)
      if (kind) {
        visit(containerChildSteps(action, kind).map(step => step.action))
      } else {
        visit(action.control?.steps)
        visit(action.control?.else)
      }
    }
  }
  visit(script.init)
  visit(script.actions)
  visit(script.teardown)
  return [...seen]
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
      const kind = debugContainerKind(action)
      if (kind) return visit(containerChildSteps(action, kind).map(step => step.action))
      return visit(action.control?.steps) || visit(action.control?.else)
    })
  return visit(script.init) || visit(script.actions) || visit(script.teardown)
}
