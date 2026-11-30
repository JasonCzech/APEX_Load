import { describe, expect, it } from 'vitest'
import {
  CANONICAL_RUNTIME_GROUPS,
  CANONICAL_RUNTIME_GROUP_IDS,
  catalogFieldsForProtocol,
  getCanonicalGroupDestination,
  getCanonicalGroupDestinationForPaths,
  getCanonicalGroupForPath,
  getCanonicalGroupForSection,
  getCanonicalRuntimeGroup,
  getCanonicalRuntimeGroupsForProtocol,
  getRuntimeFieldLocation,
  getTlsMaxVersionHttp3Warning,
  hasIgnoredSoapConfigOnHttpScript,
  hasReadOnlyScheduleCompatibility,
  isCanonicalGroupSupportedForProtocol,
  isTlsMaxVersionIncompatibleWithHttp3,
  runtimePathHasPanel,
  runtimePathInMode,
} from './canonicalRuntimeTaxonomy'
import { canonicalGroupMatchesSearch, canonicalGroupSearchFieldMatches } from './canonicalRuntimeGroupSearch'
import { RUNTIME_CONFIG_FIELDS } from '../../types/generated/runtimeConfigCatalog'

describe('canonicalRuntimeTaxonomy', () => {
  it('defines the canonical 7-group taxonomy in exact order with sentence-case labels', () => {
    expect(CANONICAL_RUNTIME_GROUP_IDS).toEqual([
      'target_identity',
      'run_logic_pacing',
      'think_time',
      'transport_connections',
      'security_proxy_auth',
      'protocol_behavior_session',
      'errors_logging_diagnostics',
    ])
    expect(CANONICAL_RUNTIME_GROUPS.map(group => ({ id: group.id, label: group.label }))).toEqual([
      { id: 'target_identity', label: 'Target & identity' },
      { id: 'run_logic_pacing', label: 'Run logic & pacing' },
      { id: 'think_time', label: 'Think time' },
      { id: 'transport_connections', label: 'Transport & connections' },
      { id: 'security_proxy_auth', label: 'Security, proxy & auth' },
      { id: 'protocol_behavior_session', label: 'Protocol behavior & session' },
      { id: 'errors_logging_diagnostics', label: 'Errors, logging & diagnostics' },
    ])
  })

  it('includes all required config paths across the 7 canonical groups', () => {
    const targetIdentity = getCanonicalRuntimeGroup('target_identity')
    expect(targetIdentity.configPaths).toEqual(
      expect.arrayContaining(['base_url', 'native_services', 'jmeter', 'sampler_schedules']),
    )

    const runLogicPacing = getCanonicalRuntimeGroup('run_logic_pacing')
    expect(runLogicPacing.configPaths).toEqual(
      expect.arrayContaining([
        'run_logic.termination_mode',
        'run_logic.blocks',
        'pacing.quota',
        'pacing.arrival_process',
        'pacing.rate_stages',
      ]),
    )

    const thinkTime = getCanonicalRuntimeGroup('think_time')
    expect(thinkTime.configPaths).toEqual(
      expect.arrayContaining(['think_time.type', 'think_time.distribution']),
    )

    const transport = getCanonicalRuntimeGroup('transport_connections')
    expect(transport.configPaths).toEqual(
      expect.arrayContaining([
        'http.version',
        'http.quic',
        'http.ip_version',
        'http.connect_timeout_ms',
        'http.request_timeout_ms',
        'http.tls_timeout_ms',
        'http.idle_timeout_ms',
        'http.page_timeout_ms',
        'http.max_conns_per_host',
        'http.max_idle_conns',
        'http.max_redirects',
        'http.challenge_delay_ms',
        'http.keep_alive',
        'http.dns_cache',
        'http.receive_buffer_bytes',
      ]),
    )

    const security = getCanonicalRuntimeGroup('security_proxy_auth')
    expect(security.configPaths).toEqual(
      expect.arrayContaining([
        'http.tls.max_version',
        'http.proxy_mode',
        'http.proxy.pac_url',
        'http.auth.type',
        'http.auth.domain',
        'http.auth.hosts',
        'soap.ws_security',
      ]),
    )

    const protocolBehavior = getCanonicalRuntimeGroup('protocol_behavior_session')
    expect(protocolBehavior.configPaths).toEqual(
      expect.arrayContaining([
        'http.default_headers',
        'http.cookies_enabled',
        'soap.version',
        'soap.namespaces',
        'soap.fault_handling',
        'http.user_agent',
        'http.accept_language',
        'http.traceparent',
        'http.http_errors_as_warnings',
        'browser_emulation',
        'web_runtime.network_simulation',
      ]),
    )

    const errorsLogging = getCanonicalRuntimeGroup('errors_logging_diagnostics')
    expect(errorsLogging.configPaths).toEqual(
      expect.arrayContaining([
        'error_handling.continue_on_error',
        'error_handling.retry_on',
        'error_handling.honor_retry_after',
        'error_handling.retry_after_max_ms',
        'error_handling.fail_transaction_on_error_message',
        'transaction_sla.default_threshold_ms',
        'transaction_sla.default_required_met_pct',
        'transaction_sla.transactions',
        'log.max_response_bytes',
        'log.redact_run_evidence',
        'results.message_detail',
        'results.property_analytics',
      ]),
    )
  })

  it('filters groups by protocol capability while keeping all 7 groups for HTTP aliases and SOAP', () => {
    expect(getCanonicalRuntimeGroupsForProtocol('http', 'author')).toHaveLength(7)
    expect(getCanonicalRuntimeGroupsForProtocol('http/1.1', 'author')).toHaveLength(7)
    expect(getCanonicalRuntimeGroupsForProtocol('http/2', 'author')).toHaveLength(7)
    expect(getCanonicalRuntimeGroupsForProtocol('http/3', 'author')).toHaveLength(7)
    expect(getCanonicalRuntimeGroupsForProtocol('https', 'author')).toHaveLength(7)
    expect(getCanonicalRuntimeGroupsForProtocol('soap', 'import')).toHaveLength(7)
    expect(getCanonicalRuntimeGroupsForProtocol('browser', 'debug')).toHaveLength(7)

    // A native protocol gets the security and session pills only when the
    // catalog places some of its own settings there (database DSN and TLS,
    // row limits); WebSocket has no security settings of its own.
    expect(isCanonicalGroupSupportedForProtocol('security_proxy_auth', 'database')).toBe(true)
    expect(isCanonicalGroupSupportedForProtocol('protocol_behavior_session', 'database')).toBe(true)
    expect(getCanonicalGroupDestination('security_proxy_auth', 'database')).toEqual({ section: 'database' })
    expect(getCanonicalGroupDestination('protocol_behavior_session', 'database')).toEqual({ section: 'database' })
    const websocketGroups = getCanonicalRuntimeGroupsForProtocol('websocket', 'author').map(g => g.id)
    expect(websocketGroups).toEqual([
      'target_identity',
      'run_logic_pacing',
      'think_time',
      'transport_connections',
      'protocol_behavior_session',
      'errors_logging_diagnostics',
    ])
    expect(isCanonicalGroupSupportedForProtocol('security_proxy_auth', 'websocket')).toBe(false)
    // A protocol with no runtime section of its own has nowhere to open them.
    expect(isCanonicalGroupSupportedForProtocol('security_proxy_auth', 'sap_gui')).toBe(false)
    // The debugger offers no session overrides for a native protocol's own
    // section, so those pills would open an empty panel there.
    for (const protocol of ['kafka', 'jms', 'database']) {
      expect(isCanonicalGroupSupportedForProtocol('security_proxy_auth', protocol, 'debug')).toBe(false)
      expect(isCanonicalGroupSupportedForProtocol('protocol_behavior_session', protocol, 'debug')).toBe(false)
    }
  })

  it('maps sections, HTTP transport sub-tabs, and config paths to canonical groups', () => {
    expect(getCanonicalGroupForSection('script_config')).toBe('target_identity')
    expect(getCanonicalGroupForSection('imported_source')).toBe('target_identity')
    expect(getCanonicalGroupForSection('runlogic')).toBe('run_logic_pacing')
    expect(getCanonicalGroupForSection('pacing')).toBe('run_logic_pacing')
    expect(getCanonicalGroupForSection('think')).toBe('think_time')
    expect(getCanonicalGroupForSection('http', 'connection')).toBe('transport_connections')
    expect(getCanonicalGroupForSection('http', 'timeouts')).toBe('transport_connections')
    expect(getCanonicalGroupForSection('http', 'tls')).toBe('security_proxy_auth')
    expect(getCanonicalGroupForSection('http', 'proxy')).toBe('security_proxy_auth')
    expect(getCanonicalGroupForSection('http', 'authentication')).toBe('security_proxy_auth')
    expect(getCanonicalGroupForSection('http', 'request_defaults')).toBe('protocol_behavior_session')
    expect(getCanonicalGroupForSection('http', 'session_cache')).toBe('protocol_behavior_session')
    expect(getCanonicalGroupForSection('soap')).toBe('protocol_behavior_session')
    expect(getCanonicalGroupForSection('browser_emulation')).toBe('protocol_behavior_session')
    expect(getCanonicalGroupForSection('web_runtime')).toBe('protocol_behavior_session')
    expect(getCanonicalGroupForSection('errors')).toBe('errors_logging_diagnostics')
    expect(getCanonicalGroupForSection('transaction_sla')).toBe('errors_logging_diagnostics')
    expect(getCanonicalGroupForSection('log')).toBe('errors_logging_diagnostics')
    expect(getCanonicalGroupForSection('database')).toBe('transport_connections')

    expect(getCanonicalGroupDestination('transport_connections', 'http')).toEqual({
      section: 'http',
      httpTransportTab: 'connection',
    })
    expect(getCanonicalGroupDestination('transport_connections', 'database')).toEqual({
      section: 'database',
    })
    expect(getCanonicalGroupDestination('security_proxy_auth', 'http')).toEqual({
      section: 'http',
      httpTransportTab: 'tls',
    })
    // WS-Security lives only in the SOAP section.
    expect(getCanonicalGroupDestination('security_proxy_auth', 'soap')).toEqual({
      section: 'soap',
    })
    // A browser script's proxy, transport and session settings are its
    // Playwright tab's, never the HTTP transport panels.
    for (const group of ['transport_connections', 'security_proxy_auth', 'protocol_behavior_session'] as const) {
      expect(getCanonicalGroupDestination(group, 'browser')).toEqual({ section: 'http', httpTransportTab: 'browser' })
    }

    expect(getCanonicalGroupForPath('config.base_url')).toBe('target_identity')
    expect(getCanonicalGroupForPath('config.run_logic.termination_mode')).toBe('run_logic_pacing')
    expect(getCanonicalGroupForPath('config.pacing.quota.tpm')).toBe('run_logic_pacing')
    expect(getCanonicalGroupForPath('config.think_time.distribution')).toBe('think_time')
    expect(getCanonicalGroupForPath('config.http.tls.max_version')).toBe('security_proxy_auth')
    expect(getCanonicalGroupForPath('config.http.proxy_mode')).toBe('security_proxy_auth')
    expect(getCanonicalGroupForPath('config.http.auth.type')).toBe('security_proxy_auth')
    expect(getCanonicalGroupForPath('config.soap.ws_security.username_token')).toBe('security_proxy_auth')
    expect(getCanonicalGroupForPath('config.soap.namespaces')).toBe('protocol_behavior_session')
    expect(getCanonicalGroupForPath('config.error_handling.continue_on_error')).toBe('errors_logging_diagnostics')
    expect(getCanonicalGroupForPath('config.log.max_response_bytes')).toBe('errors_logging_diagnostics')
  })

  it('detects TLS max_version < 1.3 incompatibility with HTTP/3 and cross-protocol notices', () => {
    expect(isTlsMaxVersionIncompatibleWithHttp3('3', '1.2')).toBe(true)
    expect(isTlsMaxVersionIncompatibleWithHttp3('auto+h3', '1.1')).toBe(true)
    expect(isTlsMaxVersionIncompatibleWithHttp3('3', '1.3')).toBe(false)
    expect(isTlsMaxVersionIncompatibleWithHttp3('3', '')).toBe(false)
    expect(isTlsMaxVersionIncompatibleWithHttp3('2', '1.2')).toBe(false)
    expect(getTlsMaxVersionHttp3Warning('3', '1.2')).toContain('HTTP/3 (QUIC) requires TLS 1.3')
    expect(getTlsMaxVersionHttp3Warning('2', '1.2')).toBeNull()

    expect(
      hasIgnoredSoapConfigOnHttpScript('http', {
        base_url: 'https://api.example.com',
        soap: { version: '1.2' },
      }),
    ).toBe(true)
    expect(
      hasIgnoredSoapConfigOnHttpScript('http/2', {
        base_url: 'https://api.example.com',
        soap: { version: '1.2' },
      }),
    ).toBe(true)
    expect(
      hasIgnoredSoapConfigOnHttpScript('https', {
        base_url: 'https://api.example.com',
        soap: { version: '1.1' },
      }),
    ).toBe(true)
    expect(
      hasIgnoredSoapConfigOnHttpScript('soap', {
        base_url: 'https://api.example.com',
        soap: { version: '1.2' },
      }),
    ).toBe(false)
    expect(
      hasIgnoredSoapConfigOnHttpScript('http', {
        base_url: 'https://api.example.com',
      }),
    ).toBe(false)

    expect(
      hasReadOnlyScheduleCompatibility({
        base_url: 'https://api.example.com',
        sampler_schedules: [{ id: 'sched-1', segments: [{ start_rps: 1, end_rps: 5, duration_seconds: 10 }] }],
      }),
    ).toBe(true)
    expect(
      hasReadOnlyScheduleCompatibility({
        base_url: 'https://api.example.com',
        jmeter: { profile: 'default', source_plan_id: 'plan-1', source_group_id: 'tg-1' },
      }),
    ).toBe(true)
    expect(
      hasReadOnlyScheduleCompatibility({
        base_url: 'https://api.example.com',
      }),
    ).toBe(false)
  })

  it('locates WebSocket settings on an HTTP script only when it runs ws_* steps', () => {
    expect(getRuntimeFieldLocation('config.websocket.reconnect.enabled', 'http')).toBeNull()
    expect(getRuntimeFieldLocation('config.websocket.reconnect.enabled', 'http', { webSocketSteps: true })).toEqual({ section: 'websocket' })
    expect(getRuntimeFieldLocation('config.websocket.reconnect.enabled', 'websocket')).toEqual({ section: 'websocket' })
    expect(getCanonicalGroupDestinationForPaths('transport_connections', 'http', ['config.websocket.reconnect.enabled'], { webSocketSteps: true }))
      .toEqual({ section: 'websocket' })
  })

  it('locates fields whose panel is outside their group default panel', () => {
    expect(getRuntimeFieldLocation('config.http.max_redirects', 'http')).toEqual({ section: 'http', httpTransportTab: 'connection' })
    expect(getRuntimeFieldLocation('config.http.challenge_delay_ms', 'http')).toEqual({ section: 'http', httpTransportTab: 'timeouts' })
    expect(getRuntimeFieldLocation('config.http.user_agent', 'http')).toEqual({ section: 'http', httpTransportTab: 'request_defaults' })
    expect(getRuntimeFieldLocation('config.http.http_errors_as_warnings', 'http')).toEqual({ section: 'http', httpTransportTab: 'session_cache' })
    expect(getRuntimeFieldLocation('config.browser_emulation.custom_user_agent', 'http')).toEqual({ section: 'browser_emulation' })
    expect(getRuntimeFieldLocation('config.web_runtime.network_simulation.mode', 'http')).toEqual({ section: 'web_runtime' })
    // Whole dot segments: http.tls never captures http.tls_timeout_ms.
    expect(getRuntimeFieldLocation('config.http.tls_timeout_ms', 'http')).toEqual({ section: 'http', httpTransportTab: 'timeouts' })
    expect(getRuntimeFieldLocation('config.http.tls.max_version', 'http')).toEqual({ section: 'http', httpTransportTab: 'tls' })
    // config.browser stays on the browser tab, apart from config.http.
    expect(getRuntimeFieldLocation('config.browser.headless', 'browser')).toEqual({ section: 'http', httpTransportTab: 'browser' })
    expect(getRuntimeFieldLocation('config.browser.headless', 'http')).toBeNull()
    // A browser script has no HTTP transport panels; the shared rows it
    // honors render on its Playwright tab.
    expect(getRuntimeFieldLocation('config.http.proxy.url', 'browser')).toBeNull()
    expect(getRuntimeFieldLocation('config.http.tls.insecure_skip_verify', 'browser')).toBeNull()
    expect(getRuntimeFieldLocation('config.http.request_timeout_ms', 'browser')).toBeNull()
    expect(getRuntimeFieldLocation('config.http.http_errors_as_warnings', 'browser')).toEqual({ section: 'http', httpTransportTab: 'browser' })
    expect(getRuntimeFieldLocation('config.browser_emulation.cache.new_user_each_iteration', 'browser')).toEqual({ section: 'http', httpTransportTab: 'browser' })
    // Hidden sections and panel-less paths have no location.
    expect(getRuntimeFieldLocation('config.browser_emulation.mode', 'browser')).toBeNull()
    expect(getRuntimeFieldLocation('config.soap.version', 'http')).toBeNull()
    expect(getRuntimeFieldLocation('config.observability.trace_carrier', 'http')).toBeNull()
  })

  it('gives every offline HTTP/SOAP config path a panel except the messaging trace carrier', () => {
    // The trace carrier is a messaging setting: HTTP and SOAP scripts never read it.
    const notForSoap = new Set(['observability.trace_carrier'])
    const missing = CANONICAL_RUNTIME_GROUPS.flatMap(group => group.configPaths)
      .filter(path => !notForSoap.has(path) && getRuntimeFieldLocation(path, 'soap') === null)
    expect(missing).toEqual([])
  })

  it('locates result diagnostics and observability on Error handling for the protocols the catalog lists', () => {
    for (const path of ['config.results.protocol_mix.max_fallback_ratio', 'config.results.protocol_mix.min_samples', 'config.results.protocol_mix']) {
      expect(getRuntimeFieldLocation(path, 'http/3'), path).toEqual({ section: 'errors' })
      expect(getRuntimeFieldLocation(path, 'java_http'), path).toEqual({ section: 'errors' })
      expect(getRuntimeFieldLocation(path, 'kafka'), path).toBeNull()
    }
    for (const protocol of ['kafka', 'jms-solace', 'jms-ibmmq', 'jms-servicebus', 'eventhubs']) {
      expect(getRuntimeFieldLocation('config.observability.trace_carrier', protocol), protocol).toEqual({ section: 'errors' })
    }
    expect(getRuntimeFieldLocation('config.observability.trace_carrier', 'soap')).toBeNull()
    expect(getRuntimeFieldLocation('config.observability.external_metrics', 'kafka')).toEqual({ section: 'errors' })
    expect(getRuntimeFieldLocation('config.results.csv_exports', 'http')).toEqual({ section: 'errors' })
    expect(runtimePathHasPanel('config.results.protocol_mix.min_samples', 'author')).toBe(true)
    expect(runtimePathHasPanel('config.observability.external_metrics', 'author')).toBe(true)
    for (const path of ['config.browser.geolocation.latitude', 'config.browser.traceparent', 'config.browser.experience_canary', 'config.browser.ept_calibration']) {
      expect(runtimePathHasPanel(path, 'author'), path).toBe(true)
    }
    expect(runtimePathHasPanel('config.browser.session.strategy', 'author')).toBe(false)
  })

  it('routes a pill to the panel of its focused fields only when the default panel holds none of them', () => {
    expect(getCanonicalGroupDestinationForPaths('protocol_behavior_session', 'http', [])).toEqual({ section: 'http', httpTransportTab: 'request_defaults' })
    expect(getCanonicalGroupDestinationForPaths('protocol_behavior_session', 'http', ['config.http.max_redirects'])).toEqual({ section: 'http', httpTransportTab: 'connection' })
    expect(
      getCanonicalGroupDestinationForPaths('protocol_behavior_session', 'http', ['config.http.max_redirects', 'config.http.accept_encoding']),
    ).toEqual({ section: 'http', httpTransportTab: 'request_defaults' })
    expect(getCanonicalGroupDestinationForPaths('target_identity', 'http', ['config.browser_emulation.mode'])).toEqual({ section: 'browser_emulation' })
    // No panel for the protocol: fall back to the group default.
    expect(getCanonicalGroupDestinationForPaths('target_identity', 'browser', ['config.browser_emulation.mode'])).toEqual({ section: 'script_config' })
    expect(getCanonicalGroupDestinationForPaths('errors_logging_diagnostics', 'http', ['config.observability.trace_carrier'])).toEqual({ section: 'errors' })
  })

  it('decides per field from the catalog scopes which modes offer a setting', () => {
    // think_time.force is an import and Author setting only (catalog scopes).
    expect(runtimePathInMode('config.think_time.force', 'author')).toBe(true)
    expect(runtimePathInMode('think_time.force', 'import')).toBe(true)
    expect(runtimePathInMode('think_time.force', 'scenario')).toBe(false)
    expect(runtimePathInMode('think_time.force', 'debug')).toBe(false)
    expect(runtimePathHasPanel('think_time.force', 'scenario')).toBe(false)
    // Its siblings stay offered everywhere; a struct follows its fields, a map key its map.
    expect(runtimePathInMode('think_time.type', 'scenario')).toBe(true)
    expect(runtimePathInMode('http.tls', 'debug')).toBe(true)
    expect(runtimePathInMode('http.default_headers.X-Trace', 'scenario')).toBe(true)
    expect(runtimePathInMode('sampler_schedules', 'scenario')).toBe(false)
    expect(runtimePathInMode('script.name', 'scenario')).toBe(true)
  })

  it('does not offer clear-only settings to edit in Author search, while import still lists them', () => {
    const clearOnly = RUNTIME_CONFIG_FIELDS.filter(field => field.clear_only).map(field => field.path)
    expect(clearOnly).toEqual(expect.arrayContaining(['config.java_http.object_schema', 'config.kafka.properties']))
    for (const protocol of ['java_http', 'kafka']) {
      expect(catalogFieldsForProtocol(protocol, 'author').filter(field => clearOnly.includes(field.path)).map(field => field.path)).toEqual([])
      expect(catalogFieldsForProtocol(protocol, 'import').some(field => clearOnly.includes(field.path))).toBe(true)
    }
  })

  it('never offers a search hit on a field the mode does not edit', () => {
    const think = getCanonicalRuntimeGroup('think_time')
    // Author has no control for the script-level force (runs ignore it; a stored
    // one shows a notice), so its search does not offer it either.
    expect(canonicalGroupSearchFieldMatches(think, 'force', undefined, 'author')).toEqual([])
    expect(canonicalGroupSearchFieldMatches(think, 'force', undefined, 'scenario')).toEqual([])
    expect(canonicalGroupSearchFieldMatches(think, 'force', undefined, 'debug')).toEqual([])
    expect(canonicalGroupMatchesSearch(think, 'think_time.force', undefined, 'scenario')).toBe(false)
  })
})

describe('provenance vocabulary', () => {
  it('names every value source with the same five words on every surface', async () => {
    const { RUNTIME_VALUE_PROVENANCE_LABELS: badges } = await import('./canonicalRuntimeTaxonomy')
    const { RUNTIME_FIELD_SOURCE_LABEL: summary } = await import('../runtimeSettingsModel')
    const words = ['Session override', 'Group override', 'Scenario default', 'Script value', 'Engine default']
    expect(Object.values(badges).sort()).toEqual([...words].sort())
    // The summary rows add only the aggregate word for a partly overridden section.
    expect(Object.values(summary).filter(label => !words.includes(label))).toEqual(['Partly overridden'])
  })
})
