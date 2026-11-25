import { describe, expect, it } from 'vitest'

import type { ScriptConfig, ScriptDefinition } from '../types/scripts'
import {
  DEBUG_OPTION_OWNED_PATHS,
  browserEmulationUserAgent,
  captureOverrideEntries,
  draftSessionRequestBody,
  effectiveDebugValue,
  isDebugSessionOverridablePath,
  promoteSessionOverrides,
  resetSessionOverride,
  scriptDefaultHeaderValue,
  sessionOverrideCount,
  sessionOverrideProvenance,
  sessionRuntimeOverrides,
  setSessionOverride,
  storedSessionRequestBody,
  storedSessionSendsScriptBody,
} from './debugSessionOverrides'
import {
  DEBUG_OVERRIDE_FIELDS,
  debugOverrideFieldsFor,
  sessionHeaderOverrides,
  thinkTimeModeUsesField,
  unrenderedSessionOverrides,
} from './debugSessionOverrideFields'
import { THINK_TIME_TYPE_OPTIONS } from './runtime-settings/scenarioOverrideOptions'
import { normalizeRuntimeOverrideFieldPath, setOverrideField } from './runtimeSettingsModel'

const HTTP_SCRIPT: ScriptDefinition = {
  name: 'Checkout',
  version: '1.0',
  protocol: 'http',
  config: {
    base_url: 'https://shop.example.test',
    http: { request_timeout_ms: 45000, keep_alive: false, default_headers: { 'X-Script': 'yes' } },
    log: { level: 'standard' },
  },
  actions: [{ name: 'Home', type: 'request', method: 'GET', target: '/' }],
}

describe('debug session overrides model', () => {
  it('lists each edited path in override_fields and leaves untouched siblings out', () => {
    const draft = setSessionOverride(undefined, 'http.request_timeout_ms', 5000)
    expect(draft?.override_fields).toEqual(['http.request_timeout_ms'])
    const row = sessionRuntimeOverrides(draft)
    expect(row).toEqual({ http: { request_timeout_ms: 5000 }, override_fields: ['http.request_timeout_ms'] })
  })

  it('refuses the paths Debug options own and the pacing the debugger skips', () => {
    for (const path of [...Object.keys(DEBUG_OPTION_OWNED_PATHS), 'think_time', 'error_handling', 'run_logic', 'pacing.type', 'pacing', 'iterations']) {
      expect(isDebugSessionOverridablePath(path)).toBe(false)
      expect(setSessionOverride(undefined, path, 'x')).toBeUndefined()
    }
    expect(isDebugSessionOverridablePath('log.max_response_bytes')).toBe(true)
    // The debugger's Log level option filters the debugger log only, so the
    // script's VUser log level is a session override like any other.
    expect(isDebugSessionOverridablePath('log.level')).toBe(true)
    expect(sessionRuntimeOverrides(setSessionOverride(undefined, 'log.level', 'extended'))).toEqual({ log: { level: 'extended' }, override_fields: ['log.level'] })
    expect(isDebugSessionOverridablePath('think_time.mean_ms')).toBe(true)
  })

  it('never sends an owned path even when a draft carries one', () => {
    // A draft built outside the session editor (a profile, an old state) with an owned path.
    const tainted = setOverrideField(setOverrideField(undefined, 'error_handling.continue_on_error', false), 'base_url', 'https://other.example.test')
    expect(sessionRuntimeOverrides(tainted)).toEqual({ base_url: 'https://other.example.test', override_fields: ['base_url'] })
    expect(sessionOverrideCount(tainted)).toBe(1)
  })

  it('resets one path, keeps the rest and drops an empty draft', () => {
    let draft = setSessionOverride(undefined, 'http.request_timeout_ms', 5000)
    draft = setSessionOverride(draft, 'http.connect_timeout_ms', 2000)
    draft = resetSessionOverride(draft, 'http.request_timeout_ms')
    expect(draft?.override_fields).toEqual(['http.connect_timeout_ms'])
    expect(resetSessionOverride(draft, 'http.connect_timeout_ms')).toBeUndefined()
  })

  it('sends no runtime_overrides at all for an empty session, so no v1 row reaches the server', () => {
    expect(sessionRuntimeOverrides(undefined)).toBeUndefined()
    expect(draftSessionRequestBody({ script: HTTP_SCRIPT, group_name: 'g' })).toEqual({ script: HTTP_SCRIPT, group_name: 'g' })
  })

  it('keys every overridden path to session_override provenance', () => {
    const draft = setSessionOverride(setSessionOverride(undefined, 'base_url', 'https://x.test'), 'http.keep_alive', true)
    expect(sessionOverrideProvenance(draft)).toEqual({ base_url: 'session_override', 'http.keep_alive': 'session_override' })
  })

  it('keeps pacing skipped for single-VUser debug but overridable in multi-VUser mode', () => {
    expect(setSessionOverride(undefined, 'pacing.delay_ms', 500)).toBeUndefined()
    const multi = setSessionOverride(undefined, 'pacing.delay_ms', 500, true)
    expect(sessionOverrideCount(multi, false)).toBe(0)
    expect(sessionOverrideCount(multi, true)).toBe(1)
    expect(sessionRuntimeOverrides(multi, true)).toEqual({ pacing: { delay_ms: 500 }, override_fields: ['pacing.delay_ms'] })
  })

  it('resolves a value session override → script → engine default', () => {
    const engine = { base_url: '', http: { request_timeout_ms: 60000, connect_timeout_ms: 30000 } }
    const draft = setSessionOverride(undefined, 'http.connect_timeout_ms', 1500)
    expect(effectiveDebugValue('http.connect_timeout_ms', { session: draft, script: HTTP_SCRIPT.config, engine })).toEqual({ value: 1500, provenance: 'session_override' })
    expect(effectiveDebugValue('http.request_timeout_ms', { session: draft, script: HTTP_SCRIPT.config, engine })).toEqual({ value: 45000, provenance: 'script' })
    expect(effectiveDebugValue('http.request_timeout_ms', { script: { base_url: '' }, engine })).toEqual({ value: 60000, provenance: 'engine_default' })
  })
})

describe('debug and replay request bodies', () => {
  const REVISION = `scr-v1-${'c'.repeat(64)}`
  const draft = setSessionOverride(setSessionOverride(undefined, 'http.request_timeout_ms', 5000), 'base_url', 'https://staging.example.test')

  it('sends an unmodified stored script as runtime_overrides only, never its body', () => {
    const body = storedSessionRequestBody(
      { script: { ...HTTP_SCRIPT, project_id: 'p1' }, group_name: 'Checkout-debug', log_level: 'info', runtime_overrides: { base_url: 'stale' } },
      { script: HTTP_SCRIPT, unsavedEdits: false, baselineRevision: REVISION, capture: 'diagnostic', networkTrace: true, overrides: draft },
    )
    expect(body).not.toHaveProperty('script')
    expect(body.expected_content_revision).toBe(REVISION)
    expect(body.group_name).toBe('Checkout-debug')
    expect(body.log_level).toBe('info')
    // The debugger's diagnostic capture travels as overrides, with the session's own fields.
    expect(body.runtime_overrides?.override_fields).toEqual(['log.extended_options', 'results.message_detail', 'http.request_timeout_ms', 'base_url'])
    expect(body.runtime_overrides?.log?.extended_options).toEqual(['advanced_trace'])
    expect(body.runtime_overrides?.results?.message_detail).toMatchObject({ mode: 'sampled', max_items: 100 })
    expect(body.runtime_overrides?.http).toEqual({ request_timeout_ms: 5000 })
    expect(body.runtime_overrides?.base_url).toBe('https://staging.example.test')
  })

  it('sends neither a body nor runtime_overrides for a stored script with script capture and no session overrides', () => {
    const body = storedSessionRequestBody({ script: HTTP_SCRIPT, group_name: 'g' }, { script: HTTP_SCRIPT, unsavedEdits: false, baselineRevision: REVISION, capture: 'script', networkTrace: true })
    expect(body).toEqual({ group_name: 'g', expected_content_revision: REVISION })
  })

  it('keeps the body of a clean stored script when no baseline revision can pin the run', () => {
    for (const baselineRevision of [undefined, null, '', '  ']) {
      const captured = { ...HTTP_SCRIPT, name: 'Checkout (captured)' }
      const body = storedSessionRequestBody({ script: captured, group_name: 'g' }, { script: HTTP_SCRIPT, unsavedEdits: false, baselineRevision, capture: 'diagnostic', networkTrace: true, overrides: draft })
      expect(body.script).toBe(captured)
      expect(body).not.toHaveProperty('expected_content_revision')
      expect(body.runtime_overrides?.override_fields).toEqual(['http.request_timeout_ms', 'base_url'])
    }
  })

  it('reports a body-sending start exactly when the request builder keeps the body', () => {
    for (const [unsavedEdits, baselineRevision] of [[false, REVISION], [false, undefined], [false, null], [false, '  '], [true, REVISION], [true, undefined]] as const) {
      const body = storedSessionRequestBody({ script: HTTP_SCRIPT, group_name: 'g' }, { script: HTTP_SCRIPT, unsavedEdits, baselineRevision, capture: 'script', networkTrace: true })
      expect(storedSessionSendsScriptBody({ unsavedEdits, baselineRevision })).toBe('script' in body)
    }
    expect(storedSessionSendsScriptBody({ unsavedEdits: false, baselineRevision: undefined })).toBe(true)
    expect(storedSessionSendsScriptBody({ unsavedEdits: false, baselineRevision: REVISION })).toBe(false)
  })

  it('keeps the draft body when the script has unsaved edits and adds only the session overrides', () => {
    const edited = { ...HTTP_SCRIPT, name: 'Checkout (edited)' }
    const body = storedSessionRequestBody({ script: edited, group_name: 'g' }, { script: edited, unsavedEdits: true, baselineRevision: REVISION, capture: 'diagnostic', networkTrace: true, overrides: draft })
    expect(body.script).toBe(edited)
    // The draft body is what runs, so nothing pins it to a stored revision.
    expect(body).not.toHaveProperty('expected_content_revision')
    expect(body.runtime_overrides?.override_fields).toEqual(['http.request_timeout_ms', 'base_url'])
  })

  it('adds the session overrides to a draft (no script id) body', () => {
    const body = draftSessionRequestBody({ script: HTTP_SCRIPT, group_name: 'g' }, draft)
    expect(body.script).toBe(HTTP_SCRIPT)
    expect(body.runtime_overrides?.override_fields).toEqual(['http.request_timeout_ms', 'base_url'])
  })

  it('expresses capture as overrides only where captureScript would change the script', () => {
    expect(captureOverrideEntries({ ...HTTP_SCRIPT, protocol: 'browser' }, 'diagnostic', true)).toEqual([])
    expect(captureOverrideEntries(HTTP_SCRIPT, 'script', true)).toEqual([])
    expect(captureOverrideEntries(HTTP_SCRIPT, 'errors', true).map(([path]) => path)).toEqual(['results.message_detail'])
    const traced = { ...HTTP_SCRIPT, config: { ...HTTP_SCRIPT.config, log: { level: 'standard', extended_options: ['advanced_trace'] } } }
    expect(captureOverrideEntries(traced, 'diagnostic', false)).toContainEqual(['log.extended_options', []])
  })
})

describe('promoting session overrides', () => {
  it('writes each overridden path into a copy of script.config', () => {
    let draft = setSessionOverride(undefined, 'http.request_timeout_ms', 5000)
    draft = setSessionOverride(draft, 'http.keep_alive', true)
    draft = setSessionOverride(draft, 'http.default_headers.X-Debug.Trace', 'on')
    draft = setSessionOverride(draft, 'soap.version', '1.2')
    const before = structuredClone(HTTP_SCRIPT.config)
    const result = promoteSessionOverrides(HTTP_SCRIPT.config, draft)
    expect(HTTP_SCRIPT.config).toEqual(before)
    expect(result.promoted).toEqual(['http.request_timeout_ms', 'http.keep_alive', 'http.default_headers.X-Debug.Trace', 'soap.version'])
    expect(result.skipped).toEqual([])
    expect(result.config.http).toEqual({ request_timeout_ms: 5000, keep_alive: true, default_headers: { 'X-Script': 'yes', 'X-Debug.Trace': 'on' } })
    expect(result.config.soap).toEqual({ version: '1.2' })
    expect(result.config.base_url).toBe('https://shop.example.test')
  })

  it('removes the script value for an explicit empty override and skips paths outside ScriptConfig', () => {
    let draft = setOverrideField(undefined, 'http.request_timeout_ms', undefined)
    draft = setOverrideField(draft, 'env.REGION', 'eu')
    const result = promoteSessionOverrides(HTTP_SCRIPT.config, draft)
    // The listed timeout with no value is the 0 the backend applies: the script's value is gone.
    expect(result.config.http?.request_timeout_ms).toBe(0)
    expect(result.promoted).toEqual(['http.request_timeout_ms'])
    expect(result.skipped).toEqual(['env.REGION'])
  })
})

describe('promoting session header overrides', () => {
  const LIST_CONFIG: ScriptConfig = {
    base_url: '',
    http: {
      default_header_list: [
        { name: 'X-First', value: '1' },
        { name: 'x-env', value: 'prod' },
        { name: 'X-ENV', value: 'old', enabled: false },
        { name: 'User-Agent', value: 'RecordedUA/1.0' },
      ],
    },
  }

  it('rewrites the ordered list entry in place and leaves no shadowed map key', () => {
    const result = promoteSessionOverrides(LIST_CONFIG, setSessionOverride(undefined, 'http.default_headers.X-Env', 'qa'))
    expect(result.config.http?.default_header_list).toEqual([
      { name: 'X-First', value: '1' },
      { name: 'x-env', value: 'qa' },
      { name: 'User-Agent', value: 'RecordedUA/1.0' },
    ])
    expect(result.config.http?.default_headers).toBeUndefined()
  })

  it('appends a new header to a script that keeps an ordered list', () => {
    const result = promoteSessionOverrides(LIST_CONFIG, setSessionOverride(undefined, 'http.default_headers.X-New', 'on'))
    expect(result.config.http?.default_header_list?.slice(-1)[0]).toEqual({ name: 'X-New', value: 'on' })
    expect(result.config.http?.default_headers).toBeUndefined()
  })

  it('keeps one map key for a case-variant name on a map-only script', () => {
    const result = promoteSessionOverrides({ base_url: '', http: { default_headers: { 'Content-Type': 'a', 'X-Keep': '1' } } }, setSessionOverride(undefined, 'http.default_headers.content-type', 'b'))
    expect(result.config.http?.default_headers).toEqual({ 'X-Keep': '1', 'content-type': 'b' })
  })

  it('removes the header from both forms for an explicit empty override', () => {
    const config: ScriptConfig = { base_url: '', http: { default_header_list: [{ name: 'Authorization', value: 'Bearer script' }], default_headers: { authorization: 'legacy', 'X-Keep': '1' } } }
    const result = promoteSessionOverrides(config, setOverrideField(undefined, 'http.default_headers.Authorization', undefined))
    expect(result.config.http?.default_header_list).toBeUndefined()
    expect(result.config.http?.default_headers).toEqual({ 'X-Keep': '1' })
  })

  it('drops User-Agent header copies when promoting a user agent', () => {
    const result = promoteSessionOverrides(LIST_CONFIG, setSessionOverride(undefined, 'http.user_agent', 'DebugUA/2.0'))
    expect(result.config.http?.user_agent).toBe('DebugUA/2.0')
    expect(result.config.http?.default_header_list?.map(entry => entry.name)).toEqual(['X-First', 'x-env', 'X-ENV'])
  })

  it('reads the script value the run would send for a header', () => {
    expect(scriptDefaultHeaderValue(LIST_CONFIG, 'X-ENV')).toBe('prod')
    expect(scriptDefaultHeaderValue({ base_url: '', http: { default_headers: { 'Content-Type': 'a' } } }, 'content-type')).toBe('a')
    expect(scriptDefaultHeaderValue({ base_url: '', http: { default_header_list: [{ name: 'X-Off', value: 'v', enabled: false }], default_headers: { 'X-Off': 'm' } } }, 'X-Off')).toBeUndefined()
    expect(scriptDefaultHeaderValue(LIST_CONFIG, 'X-Missing')).toBeUndefined()
  })
})

describe('session override fields', () => {
  it('offers only canonical override paths, never one a Debug option owns', () => {
    for (const field of DEBUG_OVERRIDE_FIELDS) {
      expect(normalizeRuntimeOverrideFieldPath(field.path)).toBe(field.path)
      expect(isDebugSessionOverridablePath(field.path)).toBe(true)
    }
  })

  it('offers SOAP fields only to SOAP scripts and HTTP transport only to HTTP-like scripts', () => {
    const soapPaths = debugOverrideFieldsFor('protocol_behavior_session', 'soap').map(field => field.path)
    expect(soapPaths).toContain('soap.version')
    expect(soapPaths).toContain('soap.fault_handling.fail_on_fault')
    expect(debugOverrideFieldsFor('protocol_behavior_session', 'http').map(field => field.path)).not.toContain('soap.version')
    expect(debugOverrideFieldsFor('transport_connections', 'browser')).toEqual([])
    expect(debugOverrideFieldsFor('target_identity', 'browser').map(field => field.path)).toEqual(['base_url'])
    expect(debugOverrideFieldsFor('security_proxy_auth', 'soap').map(field => field.path)).toContain('soap.ws_security.username_token.password')
  })

  it('offers HTTP scripts every TLS, proxy and HTTP auth session override, credentials as secret inputs', () => {
    const fields = debugOverrideFieldsFor('security_proxy_auth', 'http')
    const kinds = Object.fromEntries(fields.map(field => [field.path, field.kind]))
    expect(kinds).toMatchObject({
      'http.tls.min_version': 'select',
      'http.tls.max_version': 'select',
      'http.tls.insecure_skip_verify': 'tri',
      'http.proxy_mode': 'select',
      'http.proxy.url': 'text',
      'http.proxy.pac_url': 'url',
      'http.proxy.username': 'username',
      'http.proxy.password': 'secret',
      'http.auth.type': 'select',
      'http.auth.username': 'username',
      'http.auth.password': 'secret',
      'http.auth.token': 'secret',
      'http.auth.domain': 'text',
    })
    expect(fields.find(field => field.path === 'http.tls.max_version')?.options?.map(option => option.value)).toContain('1.3')
  })

  it('offers the VUser log level with the catalog levels', () => {
    const level = debugOverrideFieldsFor('errors_logging_diagnostics', 'http').find(field => field.path === 'log.level')
    expect(level?.options?.map(option => option.value)).toEqual(['disabled', 'standard', 'extended'])
  })

  it('agrees on which fields render for a padded or upper-case protocol name', () => {
    for (const protocol of [' SOAP ', 'SOAP', 'HTTP/2', ' http ']) {
      let draft: ReturnType<typeof setSessionOverride>
      for (const field of DEBUG_OVERRIDE_FIELDS) {
        if (debugOverrideFieldsFor(field.group, protocol).some(rendered => rendered.path === field.path)) draft = setSessionOverride(draft, field.path, 1)
      }
      expect(draft, protocol).toBeDefined()
      expect(unrenderedSessionOverrides(draft, protocol), protocol).toEqual([])
    }
  })

  it('offers a PAC script URL beside the PAC script proxy mode, so a PAC override can pass validation', () => {
    const fields = debugOverrideFieldsFor('security_proxy_auth', 'http')
    const proxyMode = fields.find(field => field.path === 'http.proxy_mode')
    expect(proxyMode?.options?.map(option => option.value)).toContain('pac')
    expect(fields.find(field => field.path === 'http.proxy.pac_url')).toMatchObject({ kind: 'url', label: 'PAC script URL' })
    const draft = setSessionOverride(setSessionOverride(undefined, 'http.proxy_mode', 'pac'), 'http.proxy.pac_url', 'https://proxy.example.test/proxy.pac')
    expect(unrenderedSessionOverrides(draft, 'http')).toEqual([])
    const body = draftSessionRequestBody({ script: HTTP_SCRIPT }, draft)
    expect(body.runtime_overrides?.http).toEqual({ proxy_mode: 'pac', proxy: { pac_url: 'https://proxy.example.test/proxy.pac' } })
  })

  it('lists header overrides by name and reports overrides no control renders', () => {
    let draft = setSessionOverride(undefined, 'http.default_headers.X-Debug', '1')
    draft = setSessionOverride(draft, 'http.page_timeout_ms', 9000)
    expect(sessionHeaderOverrides(draft)).toEqual([{ name: 'X-Debug', path: 'http.default_headers.X-Debug', value: '1' }])
    expect(unrenderedSessionOverrides(draft, 'http')).toEqual(['http.page_timeout_ms'])
    expect(unrenderedSessionOverrides(draft, 'browser')).toEqual(['http.default_headers.X-Debug', 'http.page_timeout_ms'])
  })

  it('gives every think-time type the parameters it reads', () => {
    const fields = debugOverrideFieldsFor('think_time', 'http')
    const shown = (type: string) => fields.filter(field => thinkTimeModeUsesField(field, type)).map(field => field.path)
    // pkg/engine/pacing.go computeThinkTime: the fields each mode reads.
    const reads: Record<string, string[]> = {
      none: [],
      fixed: ['think_time.mean_ms'],
      recorded: ['think_time.mean_ms'],
      random_percentage: ['think_time.mean_ms', 'think_time.min_percent', 'think_time.max_percent'],
      gaussian: ['think_time.mean_ms', 'think_time.std_ms', 'think_time.min_ms', 'think_time.max_ms'],
      uniform: ['think_time.min_ms', 'think_time.max_ms'],
      exponential: ['think_time.mean_ms'],
    }
    for (const option of THINK_TIME_TYPE_OPTIONS) {
      expect(reads[option.value], option.value).toBeDefined()
      for (const path of reads[option.value]) expect(shown(option.value), `${option.value} ${path}`).toContain(path)
    }
    expect(shown('fixed')).not.toContain('think_time.std_ms')
    expect(shown('fixed')).not.toContain('think_time.min_percent')
  })

  it('bounds every numeric field the server bounds', () => {
    const unbounded = DEBUG_OVERRIDE_FIELDS.filter(field => field.kind === 'number' && field.max === undefined).map(field => field.path)
    // Validation sets no upper bound on the WS-Security timestamp lifetime.
    expect(unbounded).toEqual(['soap.ws_security.timestamp.ttl_seconds'])
    const max = (path: string) => DEBUG_OVERRIDE_FIELDS.find(field => field.path === path)?.max
    expect(max('http.max_conns_per_host')).toBe(256)
    expect(max('http.request_timeout_ms')).toBe(3600000)
    expect(max('http.max_redirects')).toBe(50)
    expect(max('think_time.multiplier')).toBe(100)
  })

  it('offers WS-Security nonce and created to SOAP scripts', () => {
    const paths = debugOverrideFieldsFor('security_proxy_auth', 'soap').map(field => field.path)
    expect(paths).toContain('soap.ws_security.username_token.nonce')
    expect(paths).toContain('soap.ws_security.username_token.created')
    expect(debugOverrideFieldsFor('security_proxy_auth', 'http').map(field => field.path)).not.toContain('soap.ws_security.username_token.nonce')
  })

  it('offers base URL only to protocols whose executor reads it', () => {
    for (const protocol of ['kafka', 'jms', 'database', 'eventhubs']) {
      expect(debugOverrideFieldsFor('target_identity', protocol).map(field => field.path), protocol).not.toContain('base_url')
    }
    for (const protocol of ['http', 'soap', 'grpc', 'websocket', 'browser']) {
      expect(debugOverrideFieldsFor('target_identity', protocol).map(field => field.path), protocol).toContain('base_url')
    }
  })
})

describe('browser emulation and the session User-Agent', () => {
  const session = setSessionOverride(undefined, 'http.user_agent', 'SessionAgent/2')

  it('reports the emulation User-Agent as effective, since the engine applies it after the session', () => {
    const custom: ScriptConfig = { base_url: '', http: { user_agent: 'Script/1' }, browser_emulation: { mode: 'custom', custom_user_agent: 'Custom/9' } }
    expect(effectiveDebugValue('http.user_agent', { session, script: custom })).toEqual({ value: 'Custom/9', provenance: 'script' })
    const specific: ScriptConfig = { base_url: '', browser_emulation: { mode: 'specific', browser_type: 'chrome', browser_version: '120', platform: 'windows' } }
    expect(effectiveDebugValue('http.user_agent', { session, script: specific })).toEqual({ value: 'Emulated browser (chrome 120, windows)', provenance: 'script' })
  })

  it('leaves the session value effective when emulation does not own the header', () => {
    for (const emulation of [undefined, { mode: '' as const }, { mode: 'custom' as const, custom_user_agent: ' ' }]) {
      const config: ScriptConfig = { base_url: '', browser_emulation: emulation }
      expect(browserEmulationUserAgent(config)).toBeUndefined()
      expect(effectiveDebugValue('http.user_agent', { session, script: config })).toEqual({ value: 'SessionAgent/2', provenance: 'session_override' })
    }
  })
})
