import type { ScriptActionDefinition } from '../types/scripts'

// Blank action templates for each protocol family. They stay in this
// dependency-free module (re-exported by scriptEditorUtils) so the runtime
// settings models that the Test execution route loads do not import the
// editor utilities and, through them, CodeMirror.

type Action = ScriptActionDefinition

export const EMPTY_ACTION: Action = {
  name: '', type: 'GET', target: '', headers: {}, body: '',
  extractors: [], assertions: [], think_time_after: true,
}

export const EMPTY_BROWSER_ACTION: Action = {
  name: '', type: 'browser_navigate', target: '', selector: '', value: '',
  capture: { screenshot: false, full_page: false, html: false },
  think_time_after: true,
}

export const EMPTY_JMS_ACTION: Action = {
  name: '', type: 'jms_publish', target: '', headers: {}, body: '',
  params: {}, metadata: {}, extractors: [], assertions: [{ type: 'message_received' }],
  think_time_after: true,
}

export const EMPTY_WEBSOCKET_ACTION: Action = {
  name: '', type: 'ws_connect', target: '/ws', headers: {}, body: '',
  params: { timeout_ms: 30000 }, metadata: {}, extractors: [], assertions: [],
  think_time_after: true,
}

export const EMPTY_GRPC_ACTION: Action = {
  name: '', type: 'grpc_unary', target: 'package.Service/Method', headers: {}, body: '{}',
  params: { timeout_ms: 30000 }, metadata: {}, extractors: [], assertions: [{ type: 'grpc_status', expected: 0 }],
  think_time_after: true,
}

export const EMPTY_DATABASE_ACTION: Action = {
  name: '', type: 'db_query', target: 'select 1 as ok', headers: {}, body: '',
  params: { binds: [] }, metadata: {}, extractors: [], assertions: [{ type: 'row_count', expected: 1 }],
  think_time_after: true,
}

export const EMPTY_NETWORK_ACTION: Action = {
  name: '', type: 'network_health', target: 'localhost:80', headers: {}, body: '',
  params: {}, metadata: {}, extractors: [], assertions: [],
  think_time_after: true,
}

export const EMPTY_APPIUM_ACTION: Action = {
  name: '', type: 'appium_tap', target: '', headers: {}, body: '',
  params: {}, metadata: {}, extractors: [], assertions: [],
  think_time_after: true,
}

// Measures one app launch: cold closes the app first, warm sends it to the
// background. The target is the element that shows the app is ready (located
// by accessibility id unless params.using names another, as in the catalog);
// the app defaults to the session's appium:appPackage / appium:bundleId (on
// iOS one of them, config.appium.app.id or params.bundle_id must name it).
export const APPIUM_LAUNCH_APP_ACTION: Action = {
  name: 'Cold launch', type: 'appium_launch_app', target: '', headers: {}, body: '',
  params: { mode: 'cold' }, metadata: {}, extractors: [], assertions: [],
  think_time_after: true,
}

export const EMPTY_SOAP_ACTION: Action = {
  name: '', type: 'POST', method: 'POST', target: '', headers: {}, body: '',
  extractors: [], assertions: [{ type: 'status_code', expected: 200 }], think_time_after: true,
  soap: { action: '', operation: '', body_mode: 'raw_xml' },
}

export const EMPTY_JAVA_HTTP_ACTION: Action = {
  name: '', type: 'POST', method: 'POST', target: '', headers: {}, body: '',
  extractors: [], assertions: [{ type: 'status_code', expected: 200 }], think_time_after: true,
}

export const EMPTY_KAFKA_ACTION: Action = {
  name: '', type: 'kafka_produce', target: 'events', headers: {}, body: '{"id":"{{fn.uuid()}}"}',
  params: { key: '{{fn.uuid()}}' }, extractors: [], assertions: [{ type: 'offset_advanced' }],
  think_time_after: true,
}

export const EMPTY_EVENTHUBS_ACTION: Action = {
  name: '', type: 'eventhubs_produce', target: '', headers: {}, body: '',
  params: {}, metadata: {}, extractors: [], assertions: [],
  think_time_after: true,
}

export const EMPTY_JAVA_VUSER_ACTION: Action = {
  name: '', type: 'java_vuser_run', target: 'Actions',
  params: { method: 'action' }, metadata: {}, extractors: [], assertions: [],
  think_time_after: true,
}

export const EMPTY_SAPGUI_ACTION: Action = {
  name: '', type: 'sapgui_connect', target: '',
  params: {}, metadata: {}, extractors: [], assertions: [],
  think_time_after: true,
}

function templateProtocolFamily(protocol: string): string {
  const trimmed = (protocol || '').trim()
  if (trimmed === 'http/1.1' || trimmed === 'http/2' || trimmed === 'http/3') return 'http'
  if (trimmed === 'jms' || trimmed.startsWith('jms-')) return 'jms'
  return trimmed
}

/**
 * Returns a fresh cloned blank action template matching the given script
 * protocol. Stays dependency-free so runtime settings models do not pull in
 * API clients or CodeMirror.
 */
export function emptyActionForProtocol(protocol: string, name = ''): Action {
  let template: Action
  switch (templateProtocolFamily(protocol)) {
    case 'browser': template = EMPTY_BROWSER_ACTION; break
    case 'jms': template = EMPTY_JMS_ACTION; break
    case 'soap': template = EMPTY_SOAP_ACTION; break
    case 'java_http': template = EMPTY_JAVA_HTTP_ACTION; break
    case 'websocket': template = EMPTY_WEBSOCKET_ACTION; break
    case 'grpc': template = EMPTY_GRPC_ACTION; break
    case 'database': template = EMPTY_DATABASE_ACTION; break
    case 'network': template = EMPTY_NETWORK_ACTION; break
    case 'appium': template = EMPTY_APPIUM_ACTION; break
    case 'kafka': template = EMPTY_KAFKA_ACTION; break
    case 'eventhubs': template = EMPTY_EVENTHUBS_ACTION; break
    case 'java_vuser': template = EMPTY_JAVA_VUSER_ACTION; break
    case 'sap_gui': template = EMPTY_SAPGUI_ACTION; break
    default: template = EMPTY_ACTION; break
  }
  const cloned = structuredClone(template)
  if (name) cloned.name = name
  return cloned
}
