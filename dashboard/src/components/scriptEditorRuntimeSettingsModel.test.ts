import { describe, expect, it } from 'vitest'

import type { ScriptConfig, ScriptDefinition } from '../types/scripts'
import {
  buildScriptRuntimeSummary,
  patchSOAPWSSecurity,
  setSOAPTimestampEnabled,
  setSOAPTimestampTTL,
  formatBrowserEmulationSummary,
  formatDFEChain,
  formatKeyValueLines,
  formatLineList,
  formatRunBlockActions,
  formatRuntimeSettingStatusLabel,
  formatScriptProtocolLabel,
  getImportedRuntimeSectionId,
  getImportedRuntimeSettingsDestination,
  getRuntimeProtocolCapabilities,
  httpTransportTabIsAvailable,
  parseArrivalSeed,
  parseCommaList,
  parseDFEChain,
  parseExactLineList,
  parseKeyValueLines,
  rebuildRunBlockChildren,
  runtimeComparisonValue,
  runtimeOverrideFromScriptConfig,
  runBlockActionsWeightsSurviveParsing,
  runtimeSettingsSectionIsAvailable,
  scriptHasLLMActions,
  syncSOAPEnvelopeNamespace,
  transitionScriptProtocol,
  isUnrunnableLegacyHTTPProtocol,
  isUntouchedProtocolSeed,
  SCRIPT_PROTOCOL_OPTIONS,
} from './scriptEditorRuntimeSettingsModel'

function runtimeConfig(): ScriptConfig {
  return {
    base_url: 'https://example.test',
    think_time: { type: 'fixed', mean_ms: 0, ignore: false },
    pacing: { type: 'fixed_delay', delay_ms: 0 },
    run_logic: { iterations: 0, global_iterations: 0, max_transactions: 0 },
    error_handling: {
      continue_on_error: false,
      snapshot_on_error: false,
      max_retries: 0,
      retry_delay_ms: 0,
    },
    log: { level: 'standard', on_error_only: false },
    http: {
      connect_timeout_ms: 0,
      keep_alive: false,
      tls: { insecure_skip_verify: false },
    },
    browser: {
      headless: false,
      touch_mode: false,
      client_metrics: false,
      viewport: { width: 0, height: 0 },
    },
    web_runtime: {
      content_checks: [{ text: 'Access Denied', scope: 'any_response', fail_if_found: false }],
      network_simulation: { mode: 'custom', latency_ms: 0, packet_loss_pct: 0 },
      data_formatting: { auto_detect: false, chain: [{ type: 'gzip', options: { mode: 'decode' } }] },
    },
  }
}

describe('scriptEditorRuntimeSettingsModel', () => {
  it.each(['http/1.1', 'http/2'])('exposes HTTP settings and emulation for registered alias %s', protocol => {
    expect(getRuntimeProtocolCapabilities(protocol)).toMatchObject({ http: true, httpTransport: true, browserEmulation: true })
    expect(runtimeSettingsSectionIsAvailable('http', protocol)).toBe(true)
    expect(runtimeSettingsSectionIsAvailable('web_runtime', protocol)).toBe(true)
    expect(runtimeSettingsSectionIsAvailable('browser_emulation', protocol)).toBe(true)
    expect(httpTransportTabIsAvailable('browser', protocol)).toBe(false)
  })
  it('offers the WebSocket section to HTTP scripts with ws_* steps', () => {
    expect(runtimeSettingsSectionIsAvailable('websocket', 'websocket')).toBe(true)
    expect(runtimeSettingsSectionIsAvailable('websocket', 'http')).toBe(false)
    expect(runtimeSettingsSectionIsAvailable('websocket', 'http', { webSocketSteps: true })).toBe(true)
    expect(runtimeSettingsSectionIsAvailable('websocket', 'http/2', { webSocketSteps: true })).toBe(true)
    expect(runtimeSettingsSectionIsAvailable('websocket', 'soap', { webSocketSteps: true })).toBe(false)
    expect(getRuntimeProtocolCapabilities('http', { webSocketSteps: true })).toMatchObject({ webSocket: false, webSocketSettings: true })
  })
  it('derives protocol capabilities and section availability from one registry', () => {
    expect(getRuntimeProtocolCapabilities('browser')).toMatchObject({ browser: true, httpTransport: true, http: false })
    expect(getRuntimeProtocolCapabilities('java_http')).toMatchObject({ javaHttp: true, httpTransport: true })
    expect(getRuntimeProtocolCapabilities('java_vuser')).toMatchObject({ javaVuser: true, httpTransport: false, requiresBaseURL: false })
    expect(getRuntimeProtocolCapabilities('jms-solace')).toMatchObject({ jms: true, httpTransport: false })
    expect(runtimeSettingsSectionIsAvailable('http', 'soap')).toBe(true)
    // Web HTTP/HTML compatibility settings ride the shared HTTP transport, so
    // every HTTP-transport protocol edits them (mirrors the backend matrix).
    expect(runtimeSettingsSectionIsAvailable('web_runtime', 'https')).toBe(true)
    expect(runtimeSettingsSectionIsAvailable('web_runtime', 'soap')).toBe(true)
    expect(runtimeSettingsSectionIsAvailable('web_runtime', 'grpc')).toBe(false)
    expect(runtimeSettingsSectionIsAvailable('web_runtime', 'http')).toBe(true)
    expect(runtimeSettingsSectionIsAvailable('grpc', 'http')).toBe(false)
    expect(runtimeSettingsSectionIsAvailable('java_vuser', 'java_vuser')).toBe(true)
    expect(runtimeSettingsSectionIsAvailable('java_vuser', 'http')).toBe(false)
    expect(runtimeSettingsSectionIsAvailable('errors', 'grpc')).toBe(true)
  })

  it('gates browser emulation to HTTP-transport protocols (never the browser protocol)', () => {
    expect(getRuntimeProtocolCapabilities('http')).toMatchObject({ browserEmulation: true })
    expect(getRuntimeProtocolCapabilities('soap')).toMatchObject({ browserEmulation: true })
    expect(getRuntimeProtocolCapabilities('java_http')).toMatchObject({ browserEmulation: true })
    expect(getRuntimeProtocolCapabilities('browser')).toMatchObject({ browserEmulation: false })
    expect(getRuntimeProtocolCapabilities('grpc')).toMatchObject({ browserEmulation: false })
    expect(runtimeSettingsSectionIsAvailable('browser_emulation', 'http')).toBe(true)
    expect(runtimeSettingsSectionIsAvailable('browser_emulation', 'soap')).toBe(true)
    expect(runtimeSettingsSectionIsAvailable('browser_emulation', 'java_http')).toBe(true)
    expect(runtimeSettingsSectionIsAvailable('browser_emulation', 'browser')).toBe(false)
    expect(runtimeSettingsSectionIsAvailable('browser_emulation', 'grpc')).toBe(false)
    expect(runtimeSettingsSectionIsAvailable('browser_emulation', 'java_vuser')).toBe(false)
  })

  it('shows the Playwright browser sub-tab only for browser-protocol scripts', () => {
    expect(httpTransportTabIsAvailable('browser', 'browser')).toBe(true)
    expect(httpTransportTabIsAvailable('browser', 'http')).toBe(false)
    expect(httpTransportTabIsAvailable('browser', 'soap')).toBe(false)
    expect(httpTransportTabIsAvailable('connection', 'http')).toBe(true)
  })

  it('offers a browser script none of the HTTP transport panels the Playwright runtime ignores', () => {
    for (const tab of ['request_defaults', 'session_cache', 'connection', 'timeouts', 'tls', 'proxy', 'authentication'] as const) {
      expect(httpTransportTabIsAvailable(tab, 'browser')).toBe(false)
      expect(httpTransportTabIsAvailable(tab, 'http')).toBe(true)
    }
  })

  it('summarizes browser emulation for the nav button', () => {
    expect(formatBrowserEmulationSummary(undefined)).toBe('Engine default')
    expect(formatBrowserEmulationSummary({})).toBe('Engine default')
    expect(formatBrowserEmulationSummary({ mode: 'custom', custom_user_agent: 'X/1' })).toBe('Custom UA')
    expect(formatBrowserEmulationSummary({ mode: 'specific', browser_type: 'chrome', browser_version: '126', platform: 'windows' })).toBe('chrome 126 · windows')
    expect(formatBrowserEmulationSummary({ mode: 'specific', browser_type: 'safari' })).toBe('safari')
  })

  it('preserves explicit false and zero values instead of treating them as inheritance', () => {
    const override = runtimeOverrideFromScriptConfig(runtimeConfig())
    if (!override) throw new Error('expected an override projection for a defined config')
    expect(override.iterations).toBe(0)
    expect(override.think_time).toMatchObject({ mean_ms: 0, ignore: false })
    expect(override.error_handling).toMatchObject({
      continue_on_error: false,
      snapshot_on_error: false,
      max_retries: 0,
      retry_delay_ms: 0,
    })
    expect(override.http).toMatchObject({ connect_timeout_ms: 0, keep_alive: false })
    expect(override.browser_config).toMatchObject({ headless: false, touch_mode: false })

    const summary = buildScriptRuntimeSummary({ config: runtimeConfig() })
    expect(summary.runLogicLabel).toBe('0 shared iterations')
    // A fixed type with no mean still reads like every other summary, in milliseconds.
    expect(summary.thinkTimeLabel).toBe('Fixed · 0 ms × 1')
    expect(buildScriptRuntimeSummary({ config: { base_url: '' } }).thinkTimeLabel).toBe('No think-time delay')
  })

  it('words think time and log level as the other summaries do', () => {
    const summary = buildScriptRuntimeSummary({ config: { base_url: '', think_time: { type: 'gaussian', mean_ms: 3000 }, log: { level: 'extended' } } })
    expect(summary).toMatchObject({ thinkTimeLabel: 'Gaussian · 3000 ms (3 s) × 1', logLevelLabel: 'Extended' })
    expect(buildScriptRuntimeSummary({ config: { base_url: '' } }).logLevelLabel).toBe('Standard')
  })

  it('summarizes the proxy mode the engine applies when only a proxy URL is set', () => {
    expect(buildScriptRuntimeSummary({ config: { base_url: '', http: { proxy: { url: 'http://p:8080' } } } })).toMatchObject({ httpProxyMode: 'custom', httpProxySummary: 'Proxy configured' })
    expect(buildScriptRuntimeSummary({ config: { base_url: '' } })).toMatchObject({ httpProxyMode: 'none', httpProxySummary: 'Default' })
    expect(buildScriptRuntimeSummary({ config: { base_url: '', http: { proxy_mode: 'none', proxy: { url: 'http://p:8080' } } } }).httpProxyMode).toBe('none')
  })

  it('summarizes recorded think time without a meaningless zero duration', () => {
    const config = runtimeConfig()
    config.think_time = { type: 'recorded', mean_ms: 0, multiplier: 1 }
    // Worded as the Runtime settings view's context details word it on the same screen.
    expect(buildScriptRuntimeSummary({ config }).thinkTimeLabel).toBe('Recorded action delays × 1')
  })

  it('normalizes protocol defaults without overwriting explicit false and zero settings', () => {
    const script: ScriptDefinition = {
      name: 'Protocol draft',
      version: '1.0.0',
      protocol: 'http',
      config: {
        base_url: '',
        network: { port: 0, timeout_ms: 0, tls: false },
        websocket: {
          read_timeout_ms: 0,
          write_timeout_ms: 0,
          max_message_size: 0,
          compression: false,
          reconnect: false,
        },
      },
      actions: [],
    }

    const network = transitionScriptProtocol(script, 'network')
    expect(network.script.config.network).toMatchObject({ port: 0, timeout_ms: 0, tls: false })
    expect(network.script.actions[0]).toMatchObject({ name: 'Network_Health' })
    expect(network.selectedFirstAction).toBe(true)

    const websocket = transitionScriptProtocol(script, 'websocket')
    expect(websocket.script.config.websocket).toMatchObject({
      read_timeout_ms: 0,
      write_timeout_ms: 0,
      max_message_size: 0,
      compression: false,
      reconnect: false,
    })
    expect(script.actions).toEqual([])
  })

  it('changes a stored legacy https script to http without touching its steps or settings', () => {
    const script: ScriptDefinition = {
      version: '1', name: 'S', protocol: 'https',
      config: { base_url: 'https://example.test', http: { max_redirects: 5 } },
      actions: [{ type: 'http_get', name: 'Home', target: '/' }],
    }
    expect(isUnrunnableLegacyHTTPProtocol('https')).toBe(true)
    expect(isUnrunnableLegacyHTTPProtocol('web_http')).toBe(true)
    expect(isUnrunnableLegacyHTTPProtocol('http')).toBe(false)
    const next = transitionScriptProtocol(script, 'http')
    expect(next.script.protocol).toBe('http')
    expect(next.script.actions).toEqual(script.actions)
    expect(next.script.config).toEqual(script.config)
    expect(next.selectedFirstAction).toBe(false)
  })

  it('switching to Java over HTTP seeds no extractor type and keeps a stored one for review', () => {
    const script: ScriptDefinition = { version: '1', name: 'S', protocol: 'http', config: { base_url: 'https://example.test' }, actions: [] }
    const javaHTTP = transitionScriptProtocol(script, 'java_http').script.config.java_http || {}
    expect(javaHTTP).not.toHaveProperty('extractor_type')
    expect(javaHTTP).toMatchObject({ codec: 'java_serialized_object_base64', body_encoding: 'base64' })

    const stored = transitionScriptProtocol({ ...script, config: { ...script.config, java_http: { extractor_type: 'xpath' } } }, 'java_http')
    expect(stored.script.config.java_http?.extractor_type).toBe('xpath')
  })

  it('seeds a device observer draft for a local Appium and a simulator', () => {
    const script: ScriptDefinition = {
      name: 'Device draft',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: '' },
      actions: [],
    }
    const appium = transitionScriptProtocol(script, 'appium')
    expect(appium.script.config.appium).toMatchObject({
      server_url: 'http://127.0.0.1:4723',
      capabilities: { platformName: 'iOS', 'appium:automationName': 'XCUITest' },
    })
    expect(appium.script.actions[0]).toMatchObject({ name: 'Tap', type: 'appium_tap' })
    expect(appium.selectedFirstAction).toBe(true)
    const capabilities = getRuntimeProtocolCapabilities('appium')
    expect(capabilities).toMatchObject({ appium: true, requiresBaseURL: false, httpTransport: false })
    expect(runtimeSettingsSectionIsAvailable('appium', 'appium')).toBe(true)
    expect(runtimeSettingsSectionIsAvailable('appium', 'http')).toBe(false)
  })

  it('takes auto transactions none and left out as the same value', () => {
    expect(runtimeComparisonValue({ iterations: 0, auto_transactions: 'none' })).toBe(runtimeComparisonValue({ iterations: 0 }))
    expect(runtimeComparisonValue({ auto_transactions: 'per_action' })).not.toBe(runtimeComparisonValue({}))
    expect(runtimeComparisonValue({ mode: 'none' })).not.toBe(runtimeComparisonValue({}))
    expect(runtimeComparisonValue(undefined)).toBeUndefined()
  })

  it('makes each device step a transaction on a switch to Appium, and takes that back on a switch away', () => {
    const script: ScriptDefinition = {
      name: 'Device draft', version: '1.0.0', protocol: 'http', config: { base_url: '', run_logic: { iterations: 3 } }, actions: [],
    }
    const appium = transitionScriptProtocol(script, 'appium').script
    expect(appium.config.run_logic).toEqual({ iterations: 3, auto_transactions: 'per_action' })
    const back = transitionScriptProtocol(appium, 'http').script
    expect(back.config.run_logic).toEqual({ iterations: 3 })
    // A mode the author chose is kept either way.
    const chosen = transitionScriptProtocol({ ...script, config: { ...script.config, run_logic: { auto_transactions: 'none' } } }, 'appium').script
    expect(chosen.config.run_logic?.auto_transactions).toBe('none')
    const changed = structuredClone(appium)
    changed.config.run_logic = { iterations: 3, auto_transactions: 'none' }
    expect(transitionScriptProtocol(changed, 'http').script.config.run_logic?.auto_transactions).toBe('none')
    // Once the author has built steps, per_action may be theirs and stays.
    const built = structuredClone(appium)
    built.actions = [{ ...built.actions[0], target: 'Search' }]
    expect(transitionScriptProtocol(built, 'http').script.config.run_logic?.auto_transactions).toBe('per_action')
    const httpPerAction: ScriptDefinition = {
      ...script, config: { base_url: '', run_logic: { auto_transactions: 'per_action' } }, actions: [{ name: 'GET', type: 'GET', method: 'GET', target: '/' }],
    }
    const viaAppium = transitionScriptProtocol(transitionScriptProtocol(httpPerAction, 'appium').script, 'http').script
    expect(viaAppium.config.run_logic?.auto_transactions).toBe('per_action')
    // The seeded step was deleted: the draft has no steps, so the seed goes too.
    const emptied = transitionScriptProtocol({ ...appium, actions: [] }, 'http').script
    expect(emptied.config.run_logic).toEqual({ iterations: 3 })
    const initOnly = transitionScriptProtocol({ ...appium, actions: [], init: [{ name: 'Sign in', type: 'appium_tap', target: 'x' }] }, 'http').script
    expect(initOnly.config.run_logic?.auto_transactions).toBe('per_action')
    // Nothing else in run_logic: the block goes with the seed.
    const bare = transitionScriptProtocol(transitionScriptProtocol({ ...script, config: { base_url: '' } }, 'appium').script, 'http').script
    expect(bare.config.run_logic).toBeUndefined()
    // Staying on Appium seeds nothing.
    const kept = transitionScriptProtocol({ ...appium, config: { ...appium.config, run_logic: {} } }, 'appium').script
    expect(kept.config.run_logic?.auto_transactions).toBeUndefined()
  })

  it('keeps the Appium block a script carries, provider and timing included', () => {
    const script: ScriptDefinition = {
      name: 'Device', version: '1.0.0', protocol: 'http', config: {
        base_url: '',
        appium: { server_url: 'http://lab:4723', provider: { name: 'local' }, timing: { settle: 'none', hub_correction: false } },
      }, actions: [{ name: 'GET', type: 'GET', method: 'GET', target: '/' }],
    }
    const appium = transitionScriptProtocol(script, 'appium').script.config.appium
    expect(appium).toMatchObject({ server_url: 'http://lab:4723', provider: { name: 'local' }, timing: { settle: 'none', hub_correction: false } })
  })

  it('seeds an Event Hubs draft the backend can validate without pinning an auth mode', () => {
    const script: ScriptDefinition = {
      name: 'Protocol draft',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: '' },
      actions: [],
    }

    const eventhubs = transitionScriptProtocol(script, 'eventhubs')
    expect(eventhubs.script.config.eventhubs).toMatchObject({
      consumer_group: '$Default',
      timeout_ms: 5000,
      mock: true,
    })
    // Empty auth_type/start_position mean auto-detect and "latest" on the
    // engine; seeding them would silently pin SAS on an AAD namespace.
    expect(eventhubs.script.config.eventhubs?.auth_type).toBeUndefined()
    expect(eventhubs.script.config.eventhubs?.start_position).toBeUndefined()
    expect(eventhubs.script.actions[0]).toMatchObject({ name: 'Publish_Event', type: 'eventhubs_produce' })
    expect(eventhubs.selectedFirstAction).toBe(true)
  })

  it('keeps an imported Event Hubs capture config when the protocol select is re-applied', () => {
    const script: ScriptDefinition = {
      name: 'Capture import',
      version: '1.0.0',
      protocol: 'eventhubs',
      config: {
        base_url: '',
        eventhubs: {
          namespace: 'orders.servicebus.windows.net',
          event_hub: 'orders',
          auth_type: 'aad',
          start_position: 'earliest',
          consumer_group: 'load-tests',
          timeout_ms: 0,
          mock: false,
        },
      },
      actions: [{ name: 'Replay_Event', type: 'eventhubs_produce', target: 'orders' }],
    }

    const eventhubs = transitionScriptProtocol(script, 'eventhubs')
    expect(eventhubs.script.config.eventhubs).toEqual({
      namespace: 'orders.servicebus.windows.net',
      event_hub: 'orders',
      auth_type: 'aad',
      start_position: 'earliest',
      consumer_group: 'load-tests',
      timeout_ms: 0,
      mock: false,
    })
    expect(eventhubs.script.actions).toHaveLength(1)
    expect(eventhubs.selectedFirstAction).toBe(false)
  })

  it('round-trips advanced text sections without losing DFE options', () => {
    const chain = runtimeConfig().web_runtime?.data_formatting?.chain
    expect(parseDFEChain(formatDFEChain(chain))).toEqual(chain)

    const values = { env: 'perf', empty: '', region: 'east' }
    expect(parseKeyValueLines(formatKeyValueLines(values))).toEqual(values)

    const exactTokens = ['-Xmx512m', '-Dlabel=hello world ']
    expect(parseExactLineList(formatLineList(exactTokens))).toEqual(exactTokens)

    expect(syncSOAPEnvelopeNamespace('1.2', {
      soapenv: 'http://schemas.xmlsoap.org/soap/envelope/',
      custom: 'urn:custom',
    }, '1.1')).toEqual({
      soapenv: 'http://www.w3.org/2003/05/soap-envelope',
      custom: 'urn:custom',
    })
    expect(syncSOAPEnvelopeNamespace('1.2', { soapenv: 'urn:owned' }, '1.1')).toEqual({ soapenv: 'urn:owned' })
  })

  it('seeds fail_on_fault when transitioning a non-SOAP script to soap, but preserves omitted or false fail_on_fault on existing soap config', () => {
    const freshScript: ScriptDefinition = {
      name: 'New SOAP transition',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://soap.example.test' },
      actions: [],
    }
    expect(transitionScriptProtocol(freshScript, 'soap').script.config.soap?.fault_handling).toEqual({
      fail_on_fault: true,
    })

    const reloadedOmittedFault: ScriptDefinition = {
      name: 'Reloaded SOAP',
      version: '1.0.0',
      protocol: 'soap',
      config: {
        base_url: 'https://soap.example.test',
        soap: { version: '1.1', namespaces: { soapenv: 'http://schemas.xmlsoap.org/soap/envelope/' } },
      },
      actions: [{ name: 'SOAP_Request', type: 'soap_request', target: '/ws' }],
    }
    expect(transitionScriptProtocol(reloadedOmittedFault, 'soap').script.config.soap?.fault_handling).toBeUndefined()

    const explicitFalseFault: ScriptDefinition = {
      ...reloadedOmittedFault,
      config: {
        ...reloadedOmittedFault.config,
        soap: {
          ...reloadedOmittedFault.config.soap,
          fault_handling: { fail_on_fault: false },
        },
      },
    }
    expect(transitionScriptProtocol(explicitFalseFault, 'soap').script.config.soap?.fault_handling).toEqual({
      fail_on_fault: false,
    })
  })

  it('stamps fail_on_fault when a saved non-SOAP script carrying the server-serialized empty soap block switches to soap', () => {
    const savedHttp: ScriptDefinition = {
      name: 'Saved HTTP',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://soap.example.test', soap: { fault_handling: {} } },
      actions: [{ name: 'Get', type: 'http_request', target: '/' }],
    }
    expect(transitionScriptProtocol(savedHttp, 'soap').script.config.soap?.fault_handling).toEqual({ fail_on_fault: true })

    const savedHttpExplicitFalse: ScriptDefinition = {
      ...savedHttp,
      config: { ...savedHttp.config, soap: { fault_handling: { fail_on_fault: false } } },
    }
    expect(transitionScriptProtocol(savedHttpExplicitFalse, 'soap').script.config.soap?.fault_handling).toEqual({ fail_on_fault: false })

    const savedSoap: ScriptDefinition = { ...savedHttp, protocol: 'soap' }
    expect(transitionScriptProtocol(savedSoap, 'soap').script.config.soap?.fault_handling?.fail_on_fault).toBeUndefined()
  })

  it('drops an emptied WS-Security username token and an empty ws_security block', () => {
    expect(patchSOAPWSSecurity(undefined, 'username_token.nonce', true)).toEqual({ username_token: { nonce: true } })
    expect(patchSOAPWSSecurity({ username_token: { nonce: true } }, 'username_token.nonce', false)).toBeUndefined()
    expect(patchSOAPWSSecurity({ username_token: { username: 'svc' } }, 'username_token.username', '')).toBeUndefined()
    expect(patchSOAPWSSecurity({ username_token: { password_type: 'digest' } }, 'username_token.password_type', 'text')).toBeUndefined()
    expect(patchSOAPWSSecurity(
      { username_token: { username: 'svc' }, timestamp: { ttl_seconds: 60 } },
      'username_token.username',
      '',
    )).toEqual({ timestamp: { ttl_seconds: 60 } })
    expect(patchSOAPWSSecurity({ username_token: { username: 'svc', nonce: true } }, 'username_token.nonce', false))
      .toEqual({ username_token: { username: 'svc', nonce: false } })
  })

  it('turns the WS-Security timestamp on and off as a block, with an empty TTL meaning the runtime default', () => {
    expect(setSOAPTimestampEnabled(undefined, true)).toEqual({ timestamp: {} })
    expect(setSOAPTimestampEnabled({ timestamp: { ttl_seconds: 120 } }, false)).toBeUndefined()
    expect(setSOAPTimestampEnabled({ username_token: { username: 'svc' }, timestamp: {} }, false)).toEqual({ username_token: { username: 'svc' } })
    expect(setSOAPTimestampTTL({ timestamp: {} }, 120)).toEqual({ timestamp: { ttl_seconds: 120 } })
    // Clearing the TTL keeps the timestamp on with the 300 s default.
    expect(setSOAPTimestampTTL({ timestamp: { ttl_seconds: 120 } }, undefined)).toEqual({ timestamp: {} })
    expect(setSOAPTimestampTTL({ timestamp: { ttl_seconds: 120 } }, 0)).toEqual({ timestamp: {} })
  })

  it('maps imported runtime categories to their Author destinations', () => {
    expect(getImportedRuntimeSectionId('Java over HTTP')).toBe('java_http')
    expect(getImportedRuntimeSectionId('Java VM')).toBe('java_vuser')
    expect(getImportedRuntimeSectionId('Java Environment Settings')).toBe('java_vuser')
    expect(getImportedRuntimeSectionId('Web HTTP/HTML')).toBe('web_runtime')
    expect(getImportedRuntimeSettingsDestination('Proxy')).toEqual({
      section: 'http',
      httpTransportTab: 'proxy',
    })
    expect(getImportedRuntimeSettingsDestination('Authentication')).toEqual({
      section: 'http',
      httpTransportTab: 'authentication',
    })
    expect(getImportedRuntimeSettingsDestination('Security')).toEqual({
      section: 'http',
      httpTransportTab: 'tls',
    })
    expect(getImportedRuntimeSettingsDestination('Target & identity')).toEqual({
      section: 'script_config',
    })
    expect(getImportedRuntimeSettingsDestination('Run logic & pacing')).toEqual({
      section: 'runlogic',
    })
    expect(getImportedRuntimeSettingsDestination('Think time')).toEqual({
      section: 'think',
    })
    expect(getImportedRuntimeSettingsDestination('Transport & connections')).toEqual({
      section: 'http',
      httpTransportTab: 'connection',
    })
    expect(getImportedRuntimeSettingsDestination('Security, proxy & auth')).toEqual({
      section: 'http',
      httpTransportTab: 'tls',
    })
    expect(getImportedRuntimeSettingsDestination('Protocol behavior & session')).toEqual({
      section: 'http',
      httpTransportTab: 'request_defaults',
    })
    expect(getImportedRuntimeSettingsDestination('Errors, logging & diagnostics')).toEqual({
      section: 'errors',
    })
    expect(getImportedRuntimeSectionId('unknown')).toBeNull()
    expect(formatRuntimeSettingStatusLabel('compatibility_only')).toBe('Compatibility-only')
    expect(formatScriptProtocolLabel('java_vuser')).toBe('Java VUser')
  })
})

describe('run block and list helpers', () => {
  const nested = { name: 'Loop', mode: 'sequential' as const, children: [{ action: 'Browse' }] }

  it('parses comma lists without empty tokens', () => {
    expect(parseCommaList('429, , 5xx ,')).toEqual(['429', '5xx'])
  })

  it('formats only plain action children', () => {
    expect(formatRunBlockActions([{ action: 'A', weight: 60 }, { block: nested }, { action: 'B' }])).toBe('A:60, B')
  })

  it('keeps nested blocks between the actions they sat between', () => {
    const children = [{ action: 'Login' }, { block: nested }, { action: 'Logout' }]
    // No-op edit and typo fixes keep the order.
    expect(rebuildRunBlockChildren(children, 'Login, Logout', 'sequential')).toEqual(children)
    expect(rebuildRunBlockChildren(children, 'Login, Log out', 'sequential')).toEqual([{ action: 'Login' }, { block: nested }, { action: 'Log out' }])
    expect(rebuildRunBlockChildren(children, 'Logn, Logout', 'sequential')).toEqual([{ action: 'Logn' }, { block: nested }, { action: 'Logout' }])
    // Deleting the action before the nested block keeps it before the next one.
    expect(rebuildRunBlockChildren(children, 'Logout', 'sequential')).toEqual([{ block: nested }, { action: 'Logout' }])
    // Appending an action puts it after the existing order.
    expect(rebuildRunBlockChildren(children, 'Login, Logout, Exit', 'sequential')).toEqual([...children, { action: 'Exit' }])
  })

  it('stores run block weights as positive integers, as the Go int field requires', () => {
    expect(rebuildRunBlockChildren([{ action: 'Login' }], 'Login:1.5', 'random')).toEqual([{ action: 'Login', weight: 1 }])
    expect(rebuildRunBlockChildren([{ action: 'Login' }], 'Login:2.5', 'random')).toEqual([{ action: 'Login', weight: 2 }])
    expect(rebuildRunBlockChildren([{ action: 'Login' }], 'Login:1e999', 'random')).toEqual([{ action: 'Login', weight: 1 }])
    expect(JSON.stringify(rebuildRunBlockChildren([{ action: 'Login' }], 'Login:1e999', 'random'))).not.toContain('null')
    expect(rebuildRunBlockChildren([{ action: 'Login' }], 'Login:40', 'random')).toEqual([{ action: 'Login', weight: 40 }])
    // The input shows the stored integer weight, not the typed fraction.
    expect(runBlockActionsWeightsSurviveParsing('Login:1.5')).toBe(false)
    expect(runBlockActionsWeightsSurviveParsing('Login:1e999')).toBe(false)
    expect(runBlockActionsWeightsSurviveParsing('Login:40, Logout:')).toBe(true)
  })

  it('keeps leading and trailing nested blocks at the ends', () => {
    const children = [{ block: nested }, { action: 'A' }, { block: { ...nested, name: 'Tail' } }]
    expect(rebuildRunBlockChildren(children, 'A, B', 'sequential')).toEqual([{ block: nested }, { action: 'A' }, { block: { ...nested, name: 'Tail' } }, { action: 'B' }])
  })

  it('treats a child carrying both block and action as a nested block, as the engine does', () => {
    const both = { action: 'Ignored', block: nested }
    expect(formatRunBlockActions([both, { action: 'A' }])).toBe('A')
    expect(rebuildRunBlockChildren([both, { action: 'A' }], 'A', 'random')).toEqual([both, { action: 'A' }])
  })

  it('keeps or defaults weights', () => {
    expect(rebuildRunBlockChildren([{ action: 'A', weight: 70 }], 'A:70, B', 'percentage')).toEqual([{ action: 'A', weight: 70 }, { action: 'B', weight: 100 }])
    expect(rebuildRunBlockChildren([{ action: 'A', weight: 70 }], 'A:, B', 'percentage')).toEqual([{ action: 'A', weight: 70 }, { action: 'B', weight: 100 }])
    expect(rebuildRunBlockChildren([{ action: 'A' }], 'A:', 'sequential')).toEqual([{ action: 'A' }])
    expect(rebuildRunBlockChildren([{ action: 'A' }], 'A:25', 'random')).toEqual([{ action: 'A', weight: 25 }])
  })

  it('drops a weight the author deleted instead of keeping it hidden', () => {
    // "Login:3" -> "Login:" keeps the weight while it is being edited.
    expect(rebuildRunBlockChildren([{ action: 'Login', weight: 3 }], 'Login:', 'random')).toEqual([{ action: 'Login', weight: 3 }])
    // "Login:" -> "Login" removes it, so the stored block matches the text.
    for (const mode of ['sequential', 'random'] as const) {
      const rebuilt = rebuildRunBlockChildren([{ action: 'Login', weight: 3 }], 'Login', mode)
      expect(rebuilt).toEqual([{ action: 'Login' }])
      expect(formatRunBlockActions(rebuilt)).toBe('Login')
    }
    // Percentage weights are required, so a deleted weight falls back to the default.
    expect(rebuildRunBlockChildren([{ action: 'Login', weight: 70 }], 'Login', 'percentage')).toEqual([{ action: 'Login', weight: 100 }])
  })

  it('stores the arrival seed as a safe integer', () => {
    expect(parseArrivalSeed('')).toBeUndefined()
    expect(parseArrivalSeed('abc')).toBeUndefined()
    expect(parseArrivalSeed('1e999')).toBeUndefined()
    expect(parseArrivalSeed('0')).toBe(0)
    expect(parseArrivalSeed('-5.9')).toBe(-5)
    expect(parseArrivalSeed('1e20')).toBe(Number.MAX_SAFE_INTEGER)
    expect(parseArrivalSeed('-1e20')).toBe(-Number.MAX_SAFE_INTEGER)
  })

  it('keeps an imported 0% child at 0 when another weight in the percentage block is edited', () => {
    const imported = [{ action: 'A', weight: 0 }, { action: 'B', weight: 50 }]
    // The 0% is shown, so editing B's weight re-parses "A:0", not a bare "A".
    expect(formatRunBlockActions(imported, 'percentage')).toBe('A:0, B:50')
    expect(rebuildRunBlockChildren(imported, 'A:0, B:60', 'percentage')).toEqual([{ action: 'A', weight: 0 }, { action: 'B', weight: 60 }])
    // A bare name over a stored 0% keeps it rather than defaulting to 100.
    expect(rebuildRunBlockChildren(imported, 'A, B:60', 'percentage')).toEqual([{ action: 'A', weight: 0 }, { action: 'B', weight: 60 }])
    // The author can type the 0% back, and the input keeps showing it.
    expect(rebuildRunBlockChildren([{ action: 'A', weight: 30 }, { action: 'B', weight: 50 }], 'A:0, B:50', 'percentage')).toEqual(imported)
    expect(runBlockActionsWeightsSurviveParsing('A:0, B:50', 'percentage')).toBe(true)
    // Outside percentage blocks the weight floor stays 1.
    expect(runBlockActionsWeightsSurviveParsing('A:0', 'random')).toBe(false)
    expect(formatRunBlockActions(imported, 'random')).toBe('A, B:50')
  })

  it('treats a server-shaped 0% child (weight omitted) as 0% in a percentage block', () => {
    // The server writes RunLogicChild.Weight with omitempty, so a saved or
    // imported 0% child comes back with no weight key.
    const fromServer = [{ action: 'A' }, { action: 'B', weight: 50 }]
    expect(formatRunBlockActions(fromServer, 'percentage')).toBe('A:0, B:50')
    expect(rebuildRunBlockChildren(fromServer, 'A:0, B:60', 'percentage')).toEqual([{ action: 'A', weight: 0 }, { action: 'B', weight: 60 }])
    // A bare name or a trailing ":" over the weightless child keeps it at 0%.
    expect(rebuildRunBlockChildren(fromServer, 'A, B:60', 'percentage')).toEqual([{ action: 'A', weight: 0 }, { action: 'B', weight: 60 }])
    expect(rebuildRunBlockChildren(fromServer, 'A:, B:60', 'percentage')).toEqual([{ action: 'A', weight: 0 }, { action: 'B', weight: 60 }])
    // A name new to the block still defaults to 100.
    expect(rebuildRunBlockChildren(fromServer, 'A, B:50, C', 'percentage')).toEqual([{ action: 'A', weight: 0 }, { action: 'B', weight: 50 }, { action: 'C', weight: 100 }])
    // Other modes are unchanged: a weightless child stays bare.
    expect(formatRunBlockActions(fromServer, 'random')).toBe('A, B:50')
    expect(rebuildRunBlockChildren(fromServer, 'A, B:60', 'random')).toEqual([{ action: 'A' }, { action: 'B', weight: 60 }])
  })

  it('detects LLM actions the way protocol.IsLLMAction does', () => {
    expect(scriptHasLLMActions({ actions: [{ name: 'a', type: 'http_request', target: '/' }] })).toBe(false)
    expect(scriptHasLLMActions({ actions: [{ name: 'a', type: 'llm_request', target: '/' }] })).toBe(true)
    expect(scriptHasLLMActions({ actions: [{ name: 'a', type: 'http_request', target: '/', params: { llm: 'yes' } }] })).toBe(true)
    expect(scriptHasLLMActions({ actions: [{ name: 'a', type: 'http_request', target: '/', params: { llm: false } }] })).toBe(false)
    expect(scriptHasLLMActions({ actions: [{ name: 'a', type: 'http_request', target: '/', params: { stream_profile: {} } }] })).toBe(true)
    expect(scriptHasLLMActions({
      actions: [{ name: 'loop', type: 'control_loop', target: '', control: { steps: [{ name: 'c', type: 'http_request', target: '/', params: { llm_dialect: 'openai' } }] } }],
    } as Parameters<typeof scriptHasLLMActions>[0])).toBe(true)
  })
})

describe('transitionScriptProtocol on a new draft', () => {
  const draft = (): ScriptDefinition => ({ name: 'New draft', version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [] })

  it('replaces the previous choice: its untouched first step and protocol block go', () => {
    const websocket = transitionScriptProtocol(draft(), 'websocket').script
    expect(isUntouchedProtocolSeed(websocket)).toBe(true)
    const grpc = transitionScriptProtocol(websocket, 'grpc').script
    expect(grpc.actions.map(action => action.name)).toEqual(['Unary_Call'])
    expect(grpc.config.websocket).toBeUndefined()
    expect(grpc.config.grpc).toBeTruthy()

    const http = transitionScriptProtocol(transitionScriptProtocol(draft(), 'soap').script, 'http').script
    expect(http.config.soap).toBeUndefined()
    expect(http.actions).toEqual([])
  })

  it('keeps a step or block the author changed', () => {
    const websocket = transitionScriptProtocol(draft(), 'websocket').script
    const edited = { ...websocket, actions: [{ ...websocket.actions[0], target: 'wss://changed.test' }], config: { ...websocket.config, websocket: { ...websocket.config.websocket, origin: 'https://o.test' } } }
    expect(isUntouchedProtocolSeed(edited)).toBe(false)
    const grpc = transitionScriptProtocol(edited, 'grpc').script
    expect(grpc.actions.map(action => action.target)).toEqual(['wss://changed.test'])
    expect(grpc.config.websocket?.origin).toBe('https://o.test')
  })

  it('keeps settings of the WebSocket block it re-enters', () => {
    const script = { ...draft(), config: { base_url: '', websocket: { callback_interval_ms: 250 } } }
    expect(transitionScriptProtocol(script, 'websocket').script.config.websocket?.callback_interval_ms).toBe(250)
  })

  it('gives a Kafka draft its defaults and first step', () => {
    const kafka = transitionScriptProtocol(draft(), 'kafka')
    expect(kafka.script.config.kafka).toMatchObject({ acks: 'all', mock: true })
    expect(kafka.script.actions.map(action => action.type)).toEqual(['kafka_produce'])
    expect(kafka.selectedFirstAction).toBe(true)
  })

  it('offers only protocols the engine can run', () => {
    expect(SCRIPT_PROTOCOL_OPTIONS.map(option => option.value)).not.toContain('https')
  })
})
