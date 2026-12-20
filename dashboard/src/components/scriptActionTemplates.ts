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
// the app defaults to the session's appium:appPackage / appium:bundleId.
export const APPIUM_LAUNCH_APP_ACTION: Action = {
  name: 'Cold launch', type: 'appium_launch_app', target: '', headers: {}, body: '',
  params: { mode: 'cold' }, metadata: {}, extractors: [], assertions: [],
  think_time_after: true,
}

// Starting params for an action type the author picks when inserting a step,
// for types whose required params have a sensible default.
export const ACTION_TYPE_TEMPLATES: Readonly<Record<string, Action>> = {
  appium_launch_app: APPIUM_LAUNCH_APP_ACTION,
}

export const EMPTY_SOAP_ACTION: Action = {
  name: '', type: 'POST', method: 'POST', target: '', headers: {}, body: '',
  extractors: [], assertions: [{ type: 'status_code', expected: 200 }], think_time_after: true,
  soap: { action: '', operation: '', body_mode: 'raw_xml' },
}
