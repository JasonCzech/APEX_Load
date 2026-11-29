import { describe, expect, it } from 'vitest'
import { RUNTIME_CONFIG_FIELDS, RUNTIME_CONFIG_GROUPS } from '../../types/generated/runtimeConfigCatalog'
import {
  HTTP_TRANSPORT_TAB_OPTIONS,
  SCRIPT_PROTOCOL_OPTIONS,
  httpTransportTabIsAvailable,
  runtimeSettingsSectionIsAvailable,
} from '../scriptEditorRuntimeSettingsModel'
import {
  CANONICAL_RUNTIME_GROUPS,
  CANONICAL_RUNTIME_GROUP_IDS,
  catalogFieldsForProtocol,
  getCanonicalGroupDestination,
  getCanonicalGroupForPath,
  getCanonicalGroupForSection,
  getCanonicalGroupPanelPointers,
  getCanonicalGroupPanels,
  getCanonicalRuntimeGroupsForProtocol,
  getNativeTransportSectionForProtocol,
  getRuntimeFieldLocation,
  getTlsMaxVersionHttp3Warning,
  isCanonicalGroupSupportedForProtocol,
  isSharedRuntimePanel,
  isLocationInCanonicalGroup,
  isTlsMaxVersionIncompatibleWithHttp3,
  RUNTIME_PANEL_ORDER,
  RUNTIME_PANEL_SUB_GROUPS,
  BROWSER_TAB_SUB_GROUPS,
  runtimePathHasPanel,
  type CanonicalCatalogFieldRef,
} from './canonicalRuntimeTaxonomy'

// Roots the offline taxonomy must resolve without the backend catalog: the
// HTTP & SOAP surface plus the protocol-neutral blocks. Native protocol blocks,
// config.browser (kept apart from config.http) and Bruno come from the catalog.
const OFFLINE_ROOTS = [
  'base_url',
  'native_services',
  'jmeter',
  'sampler_schedules',
  'run_logic',
  'pacing',
  'think_time',
  'http',
  'soap',
  'web_runtime',
  'browser_emulation',
  'error_handling',
  'transaction_sla',
  'log',
  'results',
  'observability',
]

// The catalog generated from pkg/dsl/config_catalog.go.
async function loadGoCatalog(): Promise<CanonicalCatalogFieldRef[]> {
  return RUNTIME_CONFIG_FIELDS.map(field => ({ path: field.path, group: field.group }))
}

function rootOf(path: string): string {
  return path.replace(/^config\./, '').split('.')[0]
}

describe('canonicalRuntimeTaxonomy parity with pkg/dsl/config_catalog.go', () => {
  it('lists the catalog groups in catalog order with the catalog labels', () => {
    expect(CANONICAL_RUNTIME_GROUP_IDS).toEqual(RUNTIME_CONFIG_GROUPS.map(group => group.id))
    expect(CANONICAL_RUNTIME_GROUPS.map(group => [group.id, group.label])).toEqual(RUNTIME_CONFIG_GROUPS.map(group => [group.id, group.label]))
  })

  it('resolves every HTTP/SOAP and shared catalog path to the backend group offline', async () => {
    const catalog = await loadGoCatalog()
    expect(catalog.length).toBeGreaterThan(300)
    const mismatches: string[] = []
    for (const field of catalog) {
      const offline = getCanonicalGroupForPath(field.path)
      if (OFFLINE_ROOTS.includes(rootOf(field.path))) {
        if (offline !== field.group) mismatches.push(`${field.path}: catalog=${field.group} offline=${offline}`)
      } else if (offline !== null) {
        mismatches.push(`${field.path}: not an offline root but resolved to ${offline}`)
      }
    }
    expect(mismatches).toEqual([])
  })

  it('prefers backend catalog groups for every catalog path, native blocks included', async () => {
    const catalog = await loadGoCatalog()
    const mismatches = catalog
      .filter(field => getCanonicalGroupForPath(field.path, catalog) !== field.group)
      .map(field => field.path)
    expect(mismatches).toEqual([])
    expect(getCanonicalGroupForPath('config.kafka.sasl_password', catalog)).toBe('security_proxy_auth')
    expect(getCanonicalGroupForPath('config.jms.broker_url', catalog)).toBe('target_identity')
    // Unknown groups from a newer backend are ignored in favor of the offline map.
    expect(getCanonicalGroupForPath('config.http.version', [{ path: 'config.http.version', group: 'future_group' }])).toBe('transport_connections')
  })

  it('lists each offline config path in exactly one group and only real catalog paths', async () => {
    const catalog = await loadGoCatalog()
    const catalogPaths = catalog.map(field => field.path.replace(/^config\./, ''))
    const seen = new Map<string, string>()
    const duplicates: string[] = []
    const phantoms: string[] = []
    for (const group of CANONICAL_RUNTIME_GROUPS) {
      for (const path of group.configPaths) {
        if (seen.has(path)) duplicates.push(`${path}: ${seen.get(path)} and ${group.id}`)
        seen.set(path, group.id)
        if (path.startsWith('script.')) continue
        if (!catalogPaths.some(candidate => candidate === path || candidate.startsWith(`${path}.`))) phantoms.push(path)
      }
    }
    expect(duplicates).toEqual([])
    expect(phantoms).toEqual([])
  })
})

// Plan 5.2 places each of these where the panels render them: request
// defaults and HTTP outcome policies are protocol behavior, redirects and the
// challenge delay are transport, and the script metadata blocks are target.
const PLAN_GROUPS: Record<string, string> = {
  'config.http.user_agent': 'protocol_behavior_session',
  'config.http.accept_language': 'protocol_behavior_session',
  'config.http.traceparent': 'protocol_behavior_session',
  'config.http.traceparent_sampled': 'protocol_behavior_session',
  'config.http.http_errors_as_warnings': 'protocol_behavior_session',
  'config.http.content_check_error_limit': 'protocol_behavior_session',
  'config.http.max_redirects': 'transport_connections',
  'config.http.challenge_delay_ms': 'transport_connections',
  'config.http.dns_cache': 'transport_connections',
  'config.http.receive_buffer_bytes': 'transport_connections',
  'config.web_runtime.content_checks': 'protocol_behavior_session',
  'config.web_runtime.source_ips': 'protocol_behavior_session',
  'config.browser_emulation.browser_type': 'protocol_behavior_session',
  'config.native_services.live_tables': 'target_identity',
  'config.sampler_schedules': 'target_identity',
}

describe('canonicalRuntimeTaxonomy panel placement parity with the catalog', () => {
  it('assigns the plan 5.2 groups', () => {
    for (const [path, group] of Object.entries(PLAN_GROUPS)) {
      expect(RUNTIME_CONFIG_FIELDS.find(field => field.path === path)?.group, path).toBe(group)
    }
  })

  it('renders every catalog field on a panel of its catalog group, or on a panel shared by several groups', () => {
    const mismatches: string[] = []
    let placed = 0
    for (const field of RUNTIME_CONFIG_FIELDS) {
      const protocols = field.protocols.includes('*') ? ['http'] : field.protocols
      for (const protocol of protocols) {
        const location = getRuntimeFieldLocation(field.path, protocol, { webSocketSteps: true })
        if (!location) continue // no panel renders the field for this protocol (Bruno, SAP GUI, CSV exports)
        placed++
        if (isSharedRuntimePanel(location)) continue
        if (!isLocationInCanonicalGroup(field.group, location.section, location.httpTransportTab)) {
          mismatches.push(`${field.path} (${protocol}): catalog ${field.group}, panel ${location.section}${location.httpTransportTab ? `/${location.httpTransportTab}` : ''} (${getCanonicalGroupForSection(location.section, location.httpTransportTab)})`)
        }
      }
    }
    expect(placed).toBeGreaterThan(300)
    expect(mismatches).toEqual([])
  })

  it.each(['kafka', 'jms', 'eventhubs', 'grpc', 'database', 'network', 'appium', 'java_http', 'websocket'])('places every %s field on its own section, so a jump to one opens that section', section => {
    const fields = RUNTIME_CONFIG_FIELDS.filter(field => field.path.startsWith(`config.${section}.`))
    expect(fields.length).toBeGreaterThan(0)
    const misplaced = fields.flatMap(field => field.protocols.filter(protocol => protocol !== '*').flatMap(protocol => {
      const location = getRuntimeFieldLocation(field.path, protocol, { webSocketSteps: true })
      // A database driver and a network target render on Script configuration beside the base URL.
      return location && (location.section === section || location.section === 'script_config') ? [] : [`${field.path} (${protocol}): ${location?.section ?? 'no panel'}`]
    }))
    expect(misplaced).toEqual([])
  })

  it('opens a group pill on a panel holding the group fields without a pin', () => {
    for (const path of ['config.http.max_redirects', 'config.http.challenge_delay_ms', 'config.http.dns_cache', 'config.http.user_agent', 'config.http.traceparent']) {
      const group = getCanonicalGroupForPath(path)!
      const location = getRuntimeFieldLocation(path, 'http')!
      expect(getCanonicalGroupForSection(location.section, location.httpTransportTab), path).toBe(group)
    }
  })
})

describe('canonicalRuntimeTaxonomy path resolution', () => {
  it('matches whole dot segments so http.tls does not capture http.tls_timeout_ms', () => {
    expect(getCanonicalGroupForPath('config.http.tls_timeout_ms')).toBe('transport_connections')
    expect(getCanonicalGroupForPath('config.http.tls.max_version')).toBe('security_proxy_auth')
    expect(getCanonicalGroupForPath('config.http.tls')).toBe('security_proxy_auth')
    expect(getCanonicalGroupForPath('config.http.challenge_delay_ms')).toBe('transport_connections')
    expect(getCanonicalGroupForPath('config.http.user_agent')).toBe('protocol_behavior_session')
    expect(getCanonicalGroupForPath('config.http.accept_language')).toBe('protocol_behavior_session')
    expect(getCanonicalGroupForPath('config.http.traceparent')).toBe('protocol_behavior_session')
    expect(getCanonicalGroupForPath('config.http.max_redirects')).toBe('transport_connections')
    expect(getCanonicalGroupForPath('config.sampler_schedules')).toBe('target_identity')
    expect(getCanonicalGroupForPath('config.web_runtime.network_simulation.latency_ms')).toBe('protocol_behavior_session')
    expect(getCanonicalGroupForPath('config.http.default_headers.X-Trace')).toBe('protocol_behavior_session')
    expect(getCanonicalGroupForPath('config.soap.ws_security.username_token.password')).toBe('security_proxy_auth')
    expect(getCanonicalGroupForPath('config.browser.user_agent')).toBeNull()
    // A catalog ancestor entry must not capture a sibling that only shares its text prefix.
    expect(getCanonicalGroupForPath('config.http.tls_timeout_ms', [{ path: 'config.http.tls', group: 'security_proxy_auth' }])).toBe('transport_connections')
    expect(getCanonicalGroupForPath('config.http.proxy_mode', [{ path: 'config.http.proxy', group: 'transport_connections' }])).toBe('security_proxy_auth')
  })
})

describe('canonicalRuntimeTaxonomy navigation parity with section availability', () => {
  const protocols = [
    ...SCRIPT_PROTOCOL_OPTIONS.map(option => option.value as string),
    'http/1.1',
    'http/2',
    'http/3',
    'java_vuser',
  ]

  it.each(protocols)('sends every visible %s pill to a section the Author view renders', protocol => {
    for (const group of getCanonicalRuntimeGroupsForProtocol(protocol, 'author')) {
      const destination = getCanonicalGroupDestination(group.id, protocol)
      expect(runtimeSettingsSectionIsAvailable(destination.section, protocol), `${group.id} -> ${destination.section}`).toBe(true)
      if (destination.httpTransportTab) {
        expect(httpTransportTabIsAvailable(destination.httpTransportTab, protocol)).toBe(true)
      }
      expect(isLocationInCanonicalGroup(group.id, destination.section, destination.httpTransportTab)).toBe(true)
    }
  })

  it.each(protocols)('opens a %s pill on a panel that renders one of its group fields, when the protocol has any', protocol => {
    // Browser scripts keep HTTP transport hidden; their pills land on the HTTP
    // panels that point to the Browser settings instead.
    if (protocol === 'browser') return
    const fields = catalogFieldsForProtocol(protocol, 'author')
    for (const group of getCanonicalRuntimeGroupsForProtocol(protocol, 'author')) {
      const rendered = fields
        .filter(field => field.group === group.id)
        .map(field => getRuntimeFieldLocation(field.path, protocol))
        .filter((location): location is NonNullable<typeof location> => location !== null)
      if (rendered.length === 0) continue
      // The group is the page: it shows every panel holding its settings (a
      // Kafka script's Target & identity shows Script configuration and Kafka).
      const destination = getCanonicalGroupDestination(group.id, protocol)
      const panels = getCanonicalGroupPanels(group.id, protocol)
      expect(panels.some(panel => panel.section === destination.section), `${group.id}: destination ${destination.section} is one of its panels`).toBe(true)
      const opensOne = rendered.some(location => panels.some(panel => panel.section === location.section
        && (location.section !== 'http' || panel.httpTransportTab === location.httpTransportTab)))
      expect(opensOne, `${group.id} -> ${panels.map(panel => panel.section).join(', ')}`).toBe(true)
    }
  })

  it.each(['jms-solace', 'jms-ibmmq', 'jms-servicebus'])('routes Target & identity to the JMS section, which holds the broker URL and destination, for %s', protocol => {
    expect(getCanonicalGroupDestination('target_identity', protocol)).toEqual({ section: 'jms' })
    expect(getRuntimeFieldLocation('config.jms.broker_url', protocol)).toEqual({ section: 'jms' })
    expect(isLocationInCanonicalGroup('target_identity', 'jms')).toBe(true)
  })

  it.each(['jms-solace', 'jms-ibmmq', 'jms-servicebus'])('routes Transport & connections to the JMS section for %s', protocol => {
    expect(getNativeTransportSectionForProtocol(protocol)).toBe('jms')
    expect(getCanonicalGroupDestination('transport_connections', protocol)).toEqual({ section: 'jms' })
  })

  it('routes Transport & connections to the Kafka section for kafka', () => {
    expect(getNativeTransportSectionForProtocol('kafka')).toBe('kafka')
    expect(isCanonicalGroupSupportedForProtocol('transport_connections', 'kafka')).toBe(true)
    expect(getCanonicalRuntimeGroupsForProtocol('kafka').map(group => group.id)).toEqual([
      'target_identity',
      'run_logic_pacing',
      'think_time',
      'transport_connections',
      'security_proxy_auth',
      'protocol_behavior_session',
      'errors_logging_diagnostics',
    ])
    expect(getCanonicalGroupDestination('transport_connections', 'kafka')).toEqual({ section: 'kafka' })
    expect(getCanonicalGroupDestination('security_proxy_auth', 'kafka')).toEqual({ section: 'kafka' })
    expect(getCanonicalGroupForSection('kafka')).toBe('transport_connections')
    expect(isLocationInCanonicalGroup('transport_connections', 'kafka')).toBe(true)
    expect(getRuntimeFieldLocation('config.kafka.sasl_mechanism', 'kafka')).toEqual({ section: 'kafka' })
    expect(getRuntimeFieldLocation('config.kafka.brokers', 'http')).toBeNull()
  })

  it('places every HTTP transport tab in exactly one group', () => {
    for (const tab of HTTP_TRANSPORT_TAB_OPTIONS.filter(option => option.id !== 'browser')) {
      const owners = CANONICAL_RUNTIME_GROUP_IDS.filter(groupId => isLocationInCanonicalGroup(groupId, 'http', tab.id))
      expect(owners, tab.id).toHaveLength(1)
    }
    // The Playwright tab is shared: a browser script's transport, security and
    // session pills all land on it.
    for (const groupId of ['transport_connections', 'security_proxy_auth', 'protocol_behavior_session'] as const) {
      expect(isLocationInCanonicalGroup(groupId, 'http', 'browser'), groupId).toBe(true)
    }
    // The SOAP section is shared by Security (WS-Security) and Protocol behavior (envelope).
    expect(isLocationInCanonicalGroup('security_proxy_auth', 'soap')).toBe(true)
    expect(isLocationInCanonicalGroup('protocol_behavior_session', 'soap')).toBe(true)
  })
})

describe('HTTP/3 TLS max version warning', () => {
  it('uses the protocol alias default when config.http.version is unset', () => {
    expect(isTlsMaxVersionIncompatibleWithHttp3('', '1.2', 'http/3')).toBe(true)
    expect(isTlsMaxVersionIncompatibleWithHttp3(undefined, '1.2', 'http/3')).toBe(true)
    expect(getTlsMaxVersionHttp3Warning(undefined, '1.2', 'http/3')).toContain('HTTP/3 (QUIC) requires TLS 1.3')
    expect(isTlsMaxVersionIncompatibleWithHttp3('', '1.3', 'http/3')).toBe(false)
    expect(isTlsMaxVersionIncompatibleWithHttp3('', '1.2', 'http/2')).toBe(false)
    expect(isTlsMaxVersionIncompatibleWithHttp3('', '1.2', 'http')).toBe(false)
  })

  it('lets an explicit version override the protocol alias, like dsl.InheritedHTTPVersion', () => {
    expect(isTlsMaxVersionIncompatibleWithHttp3('2', '1.2', 'http/3')).toBe(false)
    expect(isTlsMaxVersionIncompatibleWithHttp3('HTTP/3', '1.2', 'http')).toBe(true)
    expect(isTlsMaxVersionIncompatibleWithHttp3('existing-auto', '1.2', 'http/3')).toBe(false)
  })
})

describe('canonical groups as the Author navigation', () => {
  const protocols = [...SCRIPT_PROTOCOL_OPTIONS.map(option => option.value as string), 'http/2', 'java_vuser']

  it('files every catalog field an Author panel renders in a group that shows that panel', () => {
    const missing: string[] = []
    // A field the Author view has no control for (browser session settings)
    // is set in the script source; search never offers it.
    for (const field of RUNTIME_CONFIG_FIELDS.filter(candidate => candidate.scopes.includes('author') && runtimePathHasPanel(candidate.path, 'author'))) {
      const fieldProtocols = field.protocols.includes('*') ? ['http'] : field.protocols
      for (const protocol of fieldProtocols) {
        const location = getRuntimeFieldLocation(field.path, protocol, { webSocketSteps: true })
        if (!location) continue // no Author panel renders the field for this protocol
        const same = (panel: { section: string; httpTransportTab?: string }) => panel.section === location.section && (location.section !== 'http' || panel.httpTransportTab === location.httpTransportTab)
        // Shown in the group, or pointed to from it (a browser script's
        // Playwright tab spans several groups and is kept whole).
        const shown = getCanonicalGroupPanels(field.group, protocol, { webSocketSteps: true }).some(same)
          || getCanonicalGroupPanelPointers(field.group, protocol, 'author', { webSocketSteps: true }).some(same)
        if (!shown) missing.push(`${field.path} (${protocol}): ${field.group} does not show ${location.section}${location.httpTransportTab ? `/${location.httpTransportTab}` : ''}`)
      }
    }
    expect(missing).toEqual([])
  })

  it('lists for each sub-grouped panel exactly the groups its catalog fields are filed in', () => {
    const problems: string[] = []
    for (const [section, groups] of Object.entries(RUNTIME_PANEL_SUB_GROUPS)) {
      const catalogGroups = new Set(RUNTIME_CONFIG_FIELDS
        .filter(field => field.scopes.includes('author'))
        .filter(field => field.protocols.some(protocol => getRuntimeFieldLocation(field.path, protocol === '*' ? 'http' : protocol, { webSocketSteps: true })?.section === section))
        .map(field => field.group))
      const declared = new Set(groups)
      for (const group of catalogGroups) if (!declared.has(group)) problems.push(`${section}: catalog files a field in ${group}`)
      for (const group of declared) if (!catalogGroups.has(group)) problems.push(`${section}: declares ${group} with no catalog field there`)
    }
    expect(problems).toEqual([])
  })

  it.each(protocols)('shows every Author panel of a %s script in at least one group, and every group in the panel order', protocol => {
    const shown = CANONICAL_RUNTIME_GROUP_IDS.flatMap(groupId => getCanonicalGroupPanels(groupId, protocol, { webSocketSteps: true }))
    const available = RUNTIME_PANEL_ORDER.filter(panel => runtimeSettingsSectionIsAvailable(panel.section, protocol, { webSocketSteps: true })
      && (!panel.httpTransportTab || httpTransportTabIsAvailable(panel.httpTransportTab, protocol)))
    for (const panel of available) {
      expect(shown.some(candidate => candidate.section === panel.section && candidate.httpTransportTab === panel.httpTransportTab), `${panel.section}${panel.httpTransportTab ? `/${panel.httpTransportTab}` : ''}`).toBe(true)
    }
  })

  it('splits the HTTP transport tabs over their groups and the protocol sections over theirs', () => {
    const tabs = (groupId: Parameters<typeof getCanonicalGroupPanels>[0]) => getCanonicalGroupPanels(groupId, 'http').filter(panel => panel.section === 'http').map(panel => panel.httpTransportTab)
    expect(tabs('transport_connections')).toEqual(['connection', 'timeouts'])
    expect(tabs('security_proxy_auth')).toEqual(['tls', 'proxy', 'authentication'])
    expect(tabs('protocol_behavior_session')).toEqual(['request_defaults', 'session_cache'])
    expect(getCanonicalGroupPanels('security_proxy_auth', 'kafka').map(panel => panel.section)).toEqual(['kafka'])
    expect(getCanonicalGroupPanels('security_proxy_auth', 'soap').map(panel => panel.section)).toEqual(['http', 'http', 'http', 'soap'])
    expect(getCanonicalGroupPanels('target_identity', 'jms-solace').map(panel => panel.section)).toEqual(['script_config', 'imported_source', 'jms'])
    expect(getCanonicalGroupPanels('security_proxy_auth', 'websocket')).toEqual([])
    // A browser script's Playwright tab lays its settings out in the five
    // groups the catalog files them under, so no group points elsewhere.
    for (const groupId of BROWSER_TAB_SUB_GROUPS) {
      expect(getCanonicalGroupPanels(groupId, 'browser'), groupId).toContainEqual({ section: 'http', httpTransportTab: 'browser' })
      expect(getCanonicalGroupPanelPointers(groupId, 'browser', 'author'), groupId).toEqual([])
    }
    expect(getCanonicalGroupPanels('think_time', 'browser')).not.toContainEqual({ section: 'http', httpTransportTab: 'browser' })
  })
})
