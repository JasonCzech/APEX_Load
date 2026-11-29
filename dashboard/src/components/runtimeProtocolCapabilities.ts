// Pure protocol capability tables and runtime-section availability predicates.
// Kept free of script-editor and authoring dependencies so run execution and
// summary views can classify protocols and sections without pulling editor chunks.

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
  'transaction_sla',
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

/** Return the capability flags that govern which runtime settings apply to a protocol. */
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

/** Return true when the given runtime-settings section is relevant for the script protocol. */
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

/**
 * Whether a stored script protocol is a legacy HTTP spelling (https, web,
 * web_http) no engine protocol is registered under: the run fails at start,
 * and the script runs once its protocol is http (TLS follows the base URL).
 */
export function isUnrunnableLegacyHTTPProtocol(protocol?: string): boolean {
  const normalized = (protocol || '').trim().toLowerCase()
  return normalized === 'https' || normalized === 'web' || normalized === 'web_http'
}

/** Format a script protocol identifier into a user-facing label. */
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
