// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import type { ScriptConfig, ScriptDefinition } from '../types/scripts'
import type { HTTPTransportTabId, RuntimeSettingsSectionId } from './scriptEditorRuntimeSettingsModel'
import { ScriptRuntimeSettingsView } from './ScriptRuntimeSettingsView'
import { CANONICAL_RUNTIME_GROUP_IDS, catalogFieldsForProtocol, catalogFieldsForScript, getCanonicalRuntimeGroup } from './runtime-settings/canonicalRuntimeTaxonomy'
import { isGoverningRuntimeControl } from './runtime-settings/focusRuntimeSettingControl'
import { runtimeConfigField } from '../types/generated/runtimeConfigCatalog'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

// The Author view inside the canonical group rail: each pill opens the
// section, HTTP tab and field its settings live in.

function AuthorViewState({ script: initialScript }: { script: ScriptDefinition }) {
  const [script, setScript] = useState(initialScript)
  const [section, setSection] = useState<RuntimeSettingsSectionId>('script_config')
  const [httpTab, setHttpTab] = useState<HTTPTransportTabId>('request_defaults')
  return (
    <ScriptRuntimeSettingsView
      hideSave
      script={script}
      activeSection={section}
      onSelectSection={setSection}
      activeHTTPTransportTab={httpTab}
      onSelectHTTPTransportTab={setHttpTab}
      onUpdateScript={update => setScript(update)}
    />
  )
}

/** A fresh view (section, tab and script state) for each script rendered. */
function AuthorView({ script }: { script: ScriptDefinition }) {
  return <AuthorViewState key={`${script.protocol}:${script.name}`} script={script} />
}

describe('ScriptRuntimeSettingsView canonical group rail', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => {
      root.unmount()
    })
    container.remove()
  })

  const baseScript: ScriptDefinition = {
    name: 'Checkout API',
    version: '1.0.0',
    protocol: 'http',
    config: {
      base_url: 'https://api.example.com',
      http: {
        version: 'auto+h3',
        tls: { min_version: '1.2' },
      },
    },
    actions: [],
  }

  it('navigates between canonical groups and edits the script through the Author view', () => {
    act(() => {
      root.render(<AuthorView script={{ ...baseScript, config: { base_url: 'https://api.example.com', http: { version: '3', tls: { min_version: '1.2' } } } }} />)
    })

    const securityPill = container.querySelector<HTMLButtonElement>(
      '[data-testid="runtime-settings-canonical-group-security_proxy_auth"]',
    )
    expect(securityPill).toBeTruthy()
    act(() => {
      securityPill?.click()
    })
    expect(container.querySelector('#http-transport-panel-tls')).toBeTruthy()

    const maxTlsSelect = container.querySelector<HTMLSelectElement>(
      'select[aria-label="Maximum TLS version"]',
    )
    expect(maxTlsSelect).toBeTruthy()
    act(() => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')?.set
      setter?.call(maxTlsSelect!, '1.2')
      maxTlsSelect!.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const warning = container.querySelector('[data-testid="http-tls-max-version-h3-warning"]')
    expect(warning?.textContent).toContain('HTTP/3 (QUIC) requires TLS 1.3')
  })

  it('offers a database script the groups its catalog settings sit in and opens its own section from them', () => {
    act(() => {
      root.render(
        <AuthorView
          script={{
            ...baseScript,
            protocol: 'database',
            config: {
              base_url: '',
              database: { driver: 'sqlite', dsn: ':memory:' },
            },
          }}
        />,
      )
    })

    const rail = container.querySelector('[data-testid="runtime-settings-canonical-groups"]')
    const groupIds = Array.from(rail?.querySelectorAll('button') || []).map(pill =>
      pill.getAttribute('data-canonical-group'),
    )
    // The DSN and TLS settings are security settings and the row and
    // transaction limits session settings in the catalog; both open the
    // Database section, which holds them.
    expect(groupIds).toEqual([
      'target_identity',
      'run_logic_pacing',
      'think_time',
      'transport_connections',
      'security_proxy_auth',
      'protocol_behavior_session',
      'errors_logging_diagnostics',
    ])
    act(() => {
      pill('security_proxy_auth')?.click()
    })
    // The group is the page: its heading, and the Database section's
    // security part only.
    expect(container.querySelector('#runtime-settings-active-heading')?.textContent).toBe(
      'Security, proxy & auth',
    )
    expect(pill('security_proxy_auth')?.getAttribute('aria-pressed')).toBe('true')
    const databaseGroups = () => Array.from(container.querySelectorAll('[data-runtime-section="database"] [data-canonical-group]')).map(block => block.getAttribute('data-canonical-group'))
    expect(databaseGroups()).toEqual(['security_proxy_auth'])

    const transportPill = container.querySelector<HTMLButtonElement>(
      '[data-testid="runtime-settings-canonical-group-transport_connections"]',
    )
    act(() => {
      transportPill?.click()
    })
    expect(container.querySelector('#runtime-settings-active-heading')?.textContent).toBe(
      'Transport & connections',
    )
    expect(databaseGroups()).toEqual(['transport_connections'])
  })

  function pill(groupId: string) {
    return container.querySelector<HTMLButtonElement>(
      `[data-testid="runtime-settings-canonical-group-${groupId}"]`,
    )
  }

  it('opens WS-Security from the Security pill on SOAP scripts and keeps that pill active', () => {
    act(() => {
      root.render(
        <AuthorView
          script={{
            ...baseScript,
            protocol: 'soap',
            config: { base_url: 'https://soap.example.com', soap: { version: '1.1' } },
          }}
        />,
      )
    })

    act(() => {
      pill('security_proxy_auth')?.click()
    })
    const headings = () => Array.from(container.querySelectorAll('h5')).map(heading => heading.textContent)
    expect(headings()).toContain('WS-Security UsernameToken')
    expect(headings()).not.toContain('Envelope')
    // HTTP TLS, proxy and authentication sit beside WS-Security in the group.
    const subsections = () => Array.from(container.querySelectorAll('.runtime-group-subsection-heading')).map(heading => heading.firstChild?.textContent?.trim())
    expect(subsections()).toEqual(['HTTP TLS', 'HTTP proxy', 'HTTP authentication', 'SOAP'])
    expect(pill('security_proxy_auth')?.getAttribute('aria-pressed')).toBe('true')
    expect(pill('protocol_behavior_session')?.getAttribute('aria-pressed')).toBe('false')

    // Reaching the shared SOAP section another way shows its default group.
    act(() => {
      pill('errors_logging_diagnostics')?.click()
    })
    expect(pill('errors_logging_diagnostics')?.getAttribute('aria-pressed')).toBe('true')
  })

  it('opens the JMS broker target from the Target & identity pill on JMS scripts and keeps that pill active', () => {
    act(() => {
      root.render(
        <AuthorView
          script={{
            ...baseScript,
            protocol: 'jms-solace',
            config: { base_url: '', jms: { provider: 'solace', broker_url: 'tcps://broker.example.com:55443', destination: 'orders' } },
          }}
        />,
      )
    })

    act(() => {
      pill('target_identity')?.click()
    })
    const labels = Array.from(container.querySelectorAll('label > span')).map(span => span.textContent)
    expect(labels).toContain('JMS broker URL')
    expect(labels).toContain('Solace message VPN')
    expect(container.querySelector<HTMLInputElement>('input[value="tcps://broker.example.com:55443"]')).toBeTruthy()
    expect(pill('target_identity')?.getAttribute('aria-pressed')).toBe('true')
    expect(pill('transport_connections')?.getAttribute('aria-pressed')).toBe('false')
  })

  it('opens the Kafka section on its Security sub-group from the Security pill, with consecutive pill numbers', () => {
    const scrolled: Element[] = []
    const original = Element.prototype.scrollIntoView
    Element.prototype.scrollIntoView = function scrollIntoView(this: Element) { scrolled.push(this) }
    try {
      act(() => {
        root.render(
          <AuthorView
            script={{
              name: 'Orders producer',
              version: '1.0.0',
              protocol: 'kafka',
              config: { kafka: { brokers: ['broker-1:9092'], topic: 'orders' } } as ScriptConfig,
              actions: [],
            }}
          />,
        )
      })
      expect(pill('security_proxy_auth')).toBeTruthy()
      expect(pill('protocol_behavior_session')).toBeTruthy()
      act(() => {
        pill('security_proxy_auth')?.click()
      })
      expect(pill('security_proxy_auth')?.getAttribute('aria-pressed')).toBe('true')
      const block = container.querySelector('[data-testid="kafka-runtime-section"] [data-canonical-group="security_proxy_auth"]')
      expect(block).toBeTruthy()
      expect(scrolled).toContain(block)
    } finally {
      Element.prototype.scrollIntoView = original
    }

    act(() => {
      root.render(<AuthorView script={{ ...baseScript, protocol: 'websocket', config: { base_url: 'wss://example.test' } }} />)
    })
    // Every group is listed and numbered 1 to 7; one with nothing for the
    // protocol says so when opened.
    const numbers = Array.from(container.querySelectorAll('.runtime-canonical-group-index')).map(item => item.textContent)
    expect(numbers).toEqual(['1.', '2.', '3.', '4.', '5.', '6.', '7.'])
    expect(pill('security_proxy_auth')?.getAttribute('data-applicable')).toBe('false')
    act(() => {
      pill('security_proxy_auth')?.click()
    })
    expect(container.querySelector('[data-testid="runtime-settings-group-empty"]')?.textContent).toBe('No security, proxy & auth settings apply to WebSocket scripts.')
  })

  it('shows the Kafka section under each group with only that group\'s settings, and no second section list', () => {
    act(() => {
      root.render(
        <AuthorView
          script={{
            name: 'Orders producer',
            version: '1.0.0',
            protocol: 'kafka',
            config: { kafka: { brokers: ['broker-1:9092'], topic: 'orders' } } as ScriptConfig,
            actions: [],
          }}
        />,
      )
    })
    expect(container.querySelector('[aria-label="Runtime setting categories"]')).toBeNull()
    expect(Array.from(container.querySelectorAll('[role="tab"]')).map(tab => tab.textContent)).toEqual(['Script configuration', 'Kafka'])
    const kafkaGroups = () => Array.from(container.querySelectorAll('[data-testid="kafka-runtime-section"] [data-canonical-group]')).map(block => block.getAttribute('data-canonical-group'))
    act(() => {
      pill('transport_connections')?.click()
    })
    expect(container.querySelector('[role="tab"]')).toBeNull()
    expect(pill('transport_connections')?.getAttribute('aria-pressed')).toBe('true')
    expect(kafkaGroups()).toEqual(['transport_connections'])
    expect(fieldLabels()).toContain('Operation timeout (ms)')
    expect(fieldLabels()).not.toContain('SASL authentication mechanism')

    act(() => {
      pill('security_proxy_auth')?.click()
    })
    expect(kafkaGroups()).toEqual(['security_proxy_auth'])
    expect(fieldLabels()).toContain('SASL authentication mechanism')
    expect(fieldLabels()).not.toContain('Operation timeout (ms)')

    act(() => {
      pill('target_identity')?.click()
    })
    expect(kafkaGroups()).toEqual(['target_identity', 'target_identity'])
    expect(container.querySelector('[data-catalog-path="config.kafka.brokers"]')).toBeTruthy()
    // Script configuration and Kafka sit in the group as two headed sub-sections.
    expect(Array.from(container.querySelectorAll('.runtime-group-subsection-heading')).map(heading => heading.firstChild?.textContent)).toEqual(['Script configuration', 'Kafka'])
  })

  function typeRailSearch(value: string) {
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')
    expect(search).toBeTruthy()
    act(() => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
      setter?.call(search!, value)
      search!.dispatchEvent(new Event('input', { bubbles: true }))
    })
  }

  function visibleGroupIds() {
    return Array.from(container.querySelectorAll('[data-testid="runtime-settings-canonical-groups"] button')).map(button =>
      button.getAttribute('data-canonical-group'),
    )
  }

  function fieldLabels() {
    return Array.from(container.querySelectorAll('label > span')).map(span => span.textContent?.trim())
  }

  function activeHeading() {
    return container.querySelector('#runtime-settings-active-heading')?.textContent
  }

  // Each field sits on a panel of its group other than the group's default
  // panel, so the pill must open the field's own panel.
  it.each([
    ['challenge_delay', 'transport_connections', 'Digest authentication delay (ms)', 'HTTP timeouts'],
    ['custom_user_agent', 'protocol_behavior_session', 'Browser', 'Browser emulation'],
    ['browser_type', 'protocol_behavior_session', 'Browser', 'Browser emulation'],
    ['network_simulation', 'protocol_behavior_session', 'Network simulation preset', 'Web HTTP/HTML compatibility'],
  ] as const)('opens the panel that renders the %s search hit', (query, groupId, expectedLabel, expectedHeading) => {
    act(() => {
      root.render(<AuthorView script={baseScript} />)
    })
    typeRailSearch(query)
    expect(visibleGroupIds()).toEqual([groupId])
    act(() => {
      pill(groupId)?.click()
    })
    expect(activeHeading()).toBe(getCanonicalRuntimeGroup(groupId).label)
    expect(Array.from(container.querySelectorAll('.runtime-group-subsection-heading')).map(heading => heading.firstChild?.textContent?.trim())).toContain(expectedHeading)
    expect(fieldLabels()).toContain(expectedLabel)
    expect(pill(groupId)?.getAttribute('aria-pressed')).toBe('true')
  })

  it('keeps the clicked pill active on a shared panel and shows only that group\'s part of it', () => {
    act(() => {
      root.render(
        <AuthorView
          script={{ ...baseScript, protocol: 'soap', config: { base_url: 'https://soap.example.com', soap: { version: '1.1' } } }}
        />,
      )
    })
    const soapHeadings = () => Array.from(container.querySelectorAll('[data-runtime-section="soap"] h5')).map(heading => heading.textContent)
    act(() => {
      pill('security_proxy_auth')?.click()
    })
    expect(pill('security_proxy_auth')?.getAttribute('aria-pressed')).toBe('true')
    expect(soapHeadings()).toEqual(['WS-Security UsernameToken', 'WS-Security timestamp'])
    act(() => {
      pill('protocol_behavior_session')?.click()
    })
    expect(pill('protocol_behavior_session')?.getAttribute('aria-pressed')).toBe('true')
    expect(pill('security_proxy_auth')?.getAttribute('aria-pressed')).toBe('false')
    expect(soapHeadings()).toEqual(['Envelope'])
  })

  it('keeps the group default panel when a search hit already lives there', () => {
    act(() => {
      root.render(<AuthorView script={baseScript} />)
    })
    typeRailSearch('keep_alive')
    expect(visibleGroupIds()).toEqual(['transport_connections'])
    act(() => {
      pill('transport_connections')?.click()
    })
    expect(container.querySelector('#http-transport-panel-connection')).toBeTruthy()
    expect(fieldLabels()).toContain('Keep connections alive')
  })

  // Author renders a database script's driver and a network script's target on
  // Script configuration, not in their protocol sections.
  const network = { network: { subprotocol: 'tcp', host: 'h', port: 1 } }
  it.each([
    ['database', 'driver', 'config.database.driver', { database: { driver: 'sqlite', dsn: ':memory:' } }],
    ['network', 'config.network.host', 'config.network.host', network],
    ['network', 'config.network.port', 'config.network.port', network],
    ['network', 'subprotocol', 'config.network.subprotocol', network],
  ] as const)('opens the %s search hit %s on the panel that renders it', (protocol, query, path, config) => {
    act(() => {
      root.render(<AuthorView script={{ ...baseScript, protocol, config: { base_url: '', ...config } as ScriptConfig }} />)
    })
    typeRailSearch(query)
    expect(visibleGroupIds()).toContain('target_identity')
    act(() => {
      pill('target_identity')?.click()
    })
    const rendered = Array.from(container.querySelectorAll('[data-catalog-path]')).map(element => element.getAttribute('data-catalog-path'))
    expect(rendered).toContain(path)
  })

  it('shows a browser script\'s security settings in Security, proxy & auth', () => {
    act(() => {
      root.render(<AuthorView script={{ ...baseScript, protocol: 'browser', config: { base_url: 'https://shop.example.test', browser: { engine: 'chromium' } } }} />)
    })
    act(() => {
      pill('security_proxy_auth')?.click()
    })
    expect(container.querySelector('[data-testid^="runtime-group-pointer-"]')).toBeNull()
    expect(container.querySelector('#http-transport-panel-browser')).toBeTruthy()
    const rendered = Array.from(container.querySelectorAll('[data-active-canonical-group] [data-catalog-path]')).map(element => element.getAttribute('data-catalog-path'))
    expect(rendered).toEqual(expect.arrayContaining(['config.browser.proxy.server', 'config.browser.storage_state', 'config.browser.review_policy.allow_reviewed_javascript']))
    expect(rendered).not.toContain('config.browser.engine')
  })

  it('offers a browser script no HTTP transport panel and keeps the shared settings it honors on the Playwright tab', () => {
    act(() => {
      root.render(<AuthorView script={{ ...baseScript, protocol: 'browser', config: { base_url: 'https://shop.example.test', browser: { engine: 'chromium' } } }} />)
    })
    const httpPanels = ['request-defaults', 'session-cache', 'connection', 'timeouts', 'tls', 'proxy', 'authentication']
    const rendered = new Set<string>()
    for (const groupId of CANONICAL_RUNTIME_GROUP_IDS) {
      act(() => {
        pill(groupId)?.click()
      })
      for (const panel of httpPanels) {
        expect(container.querySelector(`#http-transport-panel-${panel}`), `${groupId}: ${panel}`).toBeNull()
      }
      // Nothing points to an HTTP panel the browser script does not have.
      expect(container.querySelector('[data-testid^="runtime-group-pointer-http-"]'), groupId).toBeNull()
      container.querySelectorAll('[data-active-canonical-group] [data-catalog-path]').forEach(element => {
        rendered.add(element.getAttribute('data-catalog-path')!)
      })
    }
    expect([...rendered].filter(path => path.startsWith('config.http.'))).toEqual(['config.http.http_errors_as_warnings'])
    expect(rendered).toContain('config.browser_emulation.cache.new_user_each_iteration')
    expect(rendered).toContain('config.browser_emulation.cache.clear_cache_for_new_user')
    // The shared settings sit on the Playwright tab under Protocol behavior & session.
    act(() => {
      pill('protocol_behavior_session')?.click()
    })
    const browserPanel = container.querySelector('#http-transport-panel-browser')
    expect(browserPanel?.querySelector('[data-catalog-path="config.http.http_errors_as_warnings"]')).toBeTruthy()
    expect(browserPanel?.querySelector('[data-catalog-path="config.browser_emulation.cache.new_user_each_iteration"]')).toBeTruthy()
    // The Web HTTP/HTML section keeps the download filters and network
    // emulation the browser applies, and drops the HTTP proxy pointer.
    expect(container.querySelector('[data-testid="web-runtime-canonical-proxy-note"]')).toBeNull()
    expect(container.querySelector('[data-testid="web-runtime-source-ips"]')).toBeNull()
    expect(container.querySelector('[data-catalog-path="config.web_runtime.network_simulation.mode"], [data-runtime-section="web_runtime"]')).toBeTruthy()
  })

  it('writes a browser script\'s HTTP errors as warnings to config.http from the Playwright tab', () => {
    act(() => {
      root.render(<AuthorView script={{ ...baseScript, protocol: 'browser', config: { base_url: 'https://shop.example.test', browser: { engine: 'chromium' } } }} />)
    })
    act(() => {
      pill('protocol_behavior_session')?.click()
    })
    const select = container.querySelector<HTMLSelectElement>('#http-transport-panel-browser [data-catalog-path="config.http.http_errors_as_warnings"] select')
    expect(select).toBeTruthy()
    act(() => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')?.set
      setter?.call(select!, 'true')
      select!.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector<HTMLSelectElement>('#http-transport-panel-browser [data-catalog-path="config.http.http_errors_as_warnings"] select')?.value).toBe('true')
  })

  // Every control an Author panel renders sits in the group the catalog files
  // its setting under, sub-groups of a shared panel included (the Playwright
  // tab spans five groups, the Java VUser section two).
  const placementConfigs: Record<string, Partial<ScriptConfig>> = {
    http: { http: {} },
    soap: { soap: { version: '1.1' } } as Partial<ScriptConfig>,
    kafka: { kafka: { brokers: ['b:9092'] } } as Partial<ScriptConfig>,
    'jms-solace': { jms: {} } as Partial<ScriptConfig>,
    eventhubs: { eventhubs: {} } as Partial<ScriptConfig>,
    grpc: { grpc: {} } as Partial<ScriptConfig>,
    websocket: {},
    database: { database: { driver: 'sqlite', dsn: ':memory:' } } as Partial<ScriptConfig>,
    network: network as Partial<ScriptConfig>,
    appium: { appium: {} } as Partial<ScriptConfig>,
    java_vuser: { java_vuser: { enabled: true } } as Partial<ScriptConfig>,
    java_http: { java_http: {} } as Partial<ScriptConfig>,
    browser: { browser: { engine: 'chromium' } },
  }
  it.each(Object.keys(placementConfigs))('renders every %s setting in the group the catalog files it under', (protocol) => {
    act(() => {
      root.render(<AuthorView script={{ ...baseScript, protocol, config: { base_url: 'https://x.test', ...placementConfigs[protocol] } as ScriptConfig }} />)
    })
    const shownIn: Record<string, string[]> = {}
    for (const groupId of CANONICAL_RUNTIME_GROUP_IDS) {
      // Every group has a pill (the rail never skips one).
      const button = pill(groupId)
      expect(button, groupId).toBeTruthy()
      act(() => {
        button!.click()
      })
      container.querySelectorAll('[data-active-canonical-group] [data-catalog-path]').forEach(element => {
        const path = element.getAttribute('data-catalog-path')!
        if (!(shownIn[path] ??= []).includes(groupId)) shownIn[path].push(groupId)
      })
    }
    const misplaced = Object.entries(shownIn).flatMap(([path, groups]) => {
      const group = runtimeConfigField(path)?.group
      return group && !groups.includes(group) ? [`${path}: catalog ${group}, shown in ${groups.join('/')}`] : []
    })
    expect(misplaced).toEqual([])
  })

  // Every setting Author search offers opens a group that renders its control
  // (data-catalog-path, so the hit can take focus) or, while the current mode
  // hides it, the mode control that reveals it. A setting with no Author
  // control is not offered (PATHS_WITHOUT_PANEL, clear-only rows).
  const sweepConfigs: Record<string, Partial<ScriptConfig>> = {
    ...placementConfigs,
    'jms-ibmmq': { jms: {} } as Partial<ScriptConfig>,
    'jms-servicebus': { jms: {} } as Partial<ScriptConfig>,
  }
  it.each(Object.keys(sweepConfigs))('lands every %s Author search hit on a control in the group search opens', protocol => {
    act(() => {
      root.render(<AuthorView script={{ ...baseScript, protocol, config: { base_url: 'https://x.test', ...sweepConfigs[protocol] } as ScriptConfig }} />)
    })
    const renderedIn = new Map<string, string[]>()
    for (const groupId of CANONICAL_RUNTIME_GROUP_IDS) {
      act(() => {
        pill(groupId)?.click()
      })
      renderedIn.set(groupId, Array.from(container.querySelectorAll('[data-active-canonical-group] [data-catalog-path]')).map(element => element.getAttribute('data-catalog-path')!.replace(/^config\./, '')))
    }
    const deadEnds = catalogFieldsForScript(protocol, 'author').filter(field => {
      const target = field.path.replace(/^config\./, '')
      return !(renderedIn.get(field.group) ?? []).some(path => path === target || path.startsWith(`${target}.`) || target.startsWith(`${path}.`) || isGoverningRuntimeControl(path, target))
    }).map(field => `${field.path}@${field.group}`)
    expect(deadEnds).toEqual([])
  })

  it('focuses the mode control when a search hit is a setting the current mode hides', () => {
    act(() => {
      root.render(<AuthorView script={{ ...baseScript, config: { base_url: 'https://x.test', think_time: { type: 'fixed', mean_ms: 1000 } } }} />)
    })
    typeRailSearch(runtimeConfigField('config.think_time.std_ms')!.label!)
    expect(visibleGroupIds()).toEqual(['think_time'])
    act(() => {
      pill('think_time')?.click()
    })
    expect(container.querySelector('[data-catalog-path="config.think_time.std_ms"]')).toBeNull()
    expect((document.activeElement as HTMLElement | null)?.closest('[data-catalog-path]')?.getAttribute('data-catalog-path')).toBe('config.think_time.type')
  })

  it('focuses the workload model, not another mode control, for the in-flight limit of a closed workload', () => {
    act(() => {
      root.render(<AuthorView script={baseScript} />)
    })
    typeRailSearch(runtimeConfigField('config.run_logic.max_in_flight')!.label!)
    expect(visibleGroupIds()).toEqual(['run_logic_pacing'])
    act(() => {
      pill('run_logic_pacing')?.click()
    })
    expect(container.querySelector('[data-catalog-path="config.run_logic.max_in_flight"]')).toBeNull()
    expect((document.activeElement as HTMLElement | null)?.closest('[data-catalog-path]')?.getAttribute('data-catalog-path')).toBe('config.run_logic.workload_model')
  })

  it('does not treat an unrelated mode control in the same section as the one that reveals a setting', () => {
    expect(isGoverningRuntimeControl('run_logic.termination_mode', 'run_logic.max_in_flight')).toBe(false)
    expect(isGoverningRuntimeControl('run_logic.termination_mode', 'run_logic.block_scheduling')).toBe(false)
    expect(isGoverningRuntimeControl('http.html_parse_mode', 'http.proxy.url')).toBe(false)
    expect(isGoverningRuntimeControl('http.proxy_mode', 'http.proxy.url')).toBe(true)
    expect(isGoverningRuntimeControl('think_time.type', 'think_time.std_ms')).toBe(true)
  })

  it('does not offer the imported run order Author only shows as a notice', () => {
    const offered = new Set(catalogFieldsForScript('http', 'author').map(field => field.path))
    expect(offered.has('config.run_logic.block_scheduling')).toBe(false)
    expect(offered.has('config.run_logic.action_sequence')).toBe(false)
    // The run blocks editor, which does set execution order, is still offered.
    expect(offered.has('config.run_logic.blocks')).toBe(true)
    act(() => {
      root.render(<AuthorView script={baseScript} />)
    })
    for (const path of ['config.run_logic.block_scheduling', 'config.run_logic.action_sequence']) {
      typeRailSearch(runtimeConfigField(path)!.label!)
      expect(visibleGroupIds(), path).toEqual([])
    }
  })

  it('offers an HTTP script WebSocket settings in search only once it has WebSocket steps', () => {
    act(() => {
      root.render(<AuthorView script={baseScript} />)
    })
    typeRailSearch(runtimeConfigField('config.websocket.callback_interval_ms')!.label!)
    expect(visibleGroupIds()).toEqual([])
  })

  it('does not offer the imported JMeter metadata Author only shows as a notice', () => {
    act(() => {
      root.render(<AuthorView script={{ ...baseScript, protocol: 'kafka', config: { base_url: '', kafka: { brokers: ['b:9092'] } } as ScriptConfig }} />)
    })
    for (const path of ['config.jmeter.profile', 'config.jmeter.timezone', 'config.sampler_schedules']) {
      typeRailSearch(runtimeConfigField(path)!.label!)
      expect(visibleGroupIds(), path).toEqual([])
    }
  })

  // A browser setting the Author view has no control for (the observer
  // session, shown only as a read-only summary, and the HAR directory) is edited in
  // the script source: search never offers it, so a hit always lands on a
  // rendered control.
  it('offers in search only the browser settings the Author view renders, each in its catalog group', () => {
    act(() => {
      root.render(<AuthorView script={{ ...baseScript, protocol: 'browser', config: { base_url: 'https://x.test', browser: { engine: 'chromium' } } }} />)
    })
    const rendered = new Set<string>()
    for (const groupId of CANONICAL_RUNTIME_GROUP_IDS) {
      act(() => {
        pill(groupId)?.click()
      })
      container.querySelectorAll('[data-active-canonical-group] [data-catalog-path]').forEach(element => {
        rendered.add(`${element.getAttribute('data-catalog-path')}@${groupId}`)
      })
    }
    const deadEnds = catalogFieldsForProtocol('browser', 'author')
      .filter(field => field.path.startsWith('config.browser.'))
      .filter(field => !rendered.has(`${field.path}@${field.group}`))
      .map(field => field.path)
    expect(deadEnds).toEqual([])
    for (const path of ['config.browser.session.strategy', 'config.browser.har_artifact_dir']) {
      typeRailSearch(runtimeConfigField(path)!.label!)
      expect(visibleGroupIds(), path).toEqual([])
    }
    typeRailSearch(runtimeConfigField('config.browser.geolocation.latitude')!.label!)
    expect(visibleGroupIds()).toEqual(['target_identity'])
    typeRailSearch(runtimeConfigField('config.browser.proxy.server')!.label!)
    expect(visibleGroupIds()).toEqual(['security_proxy_auth'])
  })

  // Result diagnostics and observability the catalog offers in Author render
  // where search sends them, so no hit lands on a panel without the setting.
  it.each(['http', 'soap', 'java_http', 'kafka', 'jms-ibmmq', 'eventhubs'])('renders every %s result diagnostics and observability setting search offers', protocol => {
    act(() => {
      root.render(<AuthorView script={{ ...baseScript, protocol, config: { base_url: 'https://x.test' } as ScriptConfig }} />)
    })
    act(() => {
      pill('errors_logging_diagnostics')?.click()
    })
    const rendered = new Set(Array.from(container.querySelectorAll('[data-active-canonical-group] [data-catalog-path]')).map(element => element.getAttribute('data-catalog-path')))
    const offered = catalogFieldsForProtocol(protocol, 'author')
      .filter(field => /^config\.(results\.(protocol_mix|csv_exports)|observability)\b/.test(field.path))
    expect(offered.length).toBeGreaterThan(0)
    expect(offered.filter(field => !rendered.has(field.path)).map(field => field.path)).toEqual([])
  })

  it('opens the JVM sharing search hit in Transport & connections with the choice on screen', () => {
    act(() => {
      root.render(<AuthorView script={{ ...baseScript, protocol: 'java_vuser', config: { base_url: '', java_vuser: { enabled: true } } as ScriptConfig }} />)
    })
    typeRailSearch('JVM sharing mode')
    expect(visibleGroupIds()).toEqual(['transport_connections'])
    act(() => {
      pill('transport_connections')?.click()
    })
    expect(container.querySelector('[role="radiogroup"][aria-label="JVM sharing"]')).toBeTruthy()
    typeRailSearch('')
    act(() => {
      pill('protocol_behavior_session')?.click()
    })
    expect(pill('protocol_behavior_session')?.getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelector('[role="radiogroup"][aria-label="JVM sharing"]')).toBeNull()
    expect(container.querySelector('[role="radiogroup"][aria-label="Java VM selection"]')).toBeTruthy()
  })

  it('keeps the header short: one search, the group description folded, no second section list', () => {
    act(() => {
      root.render(<AuthorView script={baseScript} />)
    })
    expect(container.querySelectorAll('input[type="search"]')).toHaveLength(1)
    const about = container.querySelector<HTMLDetailsElement>('details[data-testid="runtime-editor-active-group-summary"]')
    expect(about).toBeTruthy()
    expect(about?.open).toBe(false)
    expect(about?.querySelector('summary')?.textContent).toBe('Target & identity')
    expect(container.querySelector('.runtime-settings-tabs, [aria-label="Runtime setting categories"]')).toBeNull()
    // The selected group's first field follows the header directly.
    const detail = container.querySelector('.runtime-settings-detail')
    expect(detail?.querySelector('input, select, textarea')).toBeTruthy()
  })

  it('renders vertical subcategory tabs for multi-panel groups and supports click, keyboard navigation, search auto-select, and Debug read-only', () => {
    act(() => {
      root.render(<AuthorView script={baseScript} />)
    })

    // Single-panel group renders no vertical subcategory tablist.
    act(() => {
      pill('think_time')?.click()
    })
    expect(container.querySelector('[role="tablist"]')).toBeNull()

    // Multi-panel group renders vertical tabs with non-active subcategories hidden in DOM.
    act(() => {
      pill('transport_connections')?.click()
    })
    const tablist = container.querySelector<HTMLElement>('[role="tablist"]')
    expect(tablist?.getAttribute('aria-orientation')).toBe('vertical')
    expect(tablist?.getAttribute('aria-label')).toBe('Transport & connections subcategories')
    const tabs = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(tabs.map(tab => tab.textContent)).toEqual(['HTTP connection', 'HTTP timeouts'])
    expect(tabs[0].getAttribute('aria-selected')).toBe('true')
    expect(tabs[1].getAttribute('aria-selected')).toBe('false')
    expect(tabs[0].hasAttribute('aria-controls')).toBe(false)
    expect((container.querySelector('#http-transport-panel-connection') as HTMLElement).hidden).toBe(false)
    expect((container.querySelector('#http-transport-panel-timeouts') as HTMLElement).hidden).toBe(true)

    // Keyboard ArrowDown moves to HTTP timeouts and reveals its panel.
    act(() => {
      tabs[0].focus()
      tabs[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }))
    })
    expect(tabs[1].getAttribute('aria-selected')).toBe('true')
    expect((container.querySelector('#http-transport-panel-connection') as HTMLElement).hidden).toBe(true)
    expect((container.querySelector('#http-transport-panel-timeouts') as HTMLElement).hidden).toBe(false)

    // Typing a query for another subcategory auto-selects it cleanly.
    act(() => {
      tabs[0].click()
    })
    expect(tabs[0].getAttribute('aria-selected')).toBe('true')
    typeRailSearch('request timeout')
    expect(tabs[1].getAttribute('aria-selected')).toBe('true')
    typeRailSearch('')

    // Initial unpinned Target & identity on Kafka retains its group pill when clicking Kafka subcategory tab.
    act(() => {
      root.render(
        <AuthorView
          script={{
            ...baseScript,
            protocol: 'kafka',
            config: { kafka: { brokers: ['broker-1:9092'] } } as ScriptConfig,
          }}
        />,
      )
    })
    expect(pill('target_identity')?.getAttribute('aria-pressed')).toBe('true')
    const kafkaTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(
      tab => tab.textContent === 'Kafka',
    )!
    act(() => {
      kafkaTab.click()
    })
    expect(pill('target_identity')?.getAttribute('aria-pressed')).toBe('true')
    expect((container.querySelector('[data-runtime-section="kafka"]') as HTMLElement).hidden).toBe(false)
    expect((container.querySelector('[data-runtime-section="script_config"]') as HTMLElement).hidden).toBe(true)

    // SOAP Security, proxy & auth keeps its group pill active when switching to the SOAP vertical tab.
    act(() => {
      root.render(
        <AuthorView
          script={{
            ...baseScript,
            protocol: 'soap',
            config: { base_url: 'https://soap.example.com', soap: { version: '1.1' } },
          }}
        />,
      )
    })
    act(() => {
      pill('security_proxy_auth')?.click()
    })
    const soapTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(
      tab => tab.textContent === 'SOAP',
    )!
    act(() => {
      soapTab.click()
    })
    expect(pill('security_proxy_auth')?.getAttribute('aria-pressed')).toBe('true')
    expect((container.querySelector('[data-runtime-section="soap"]') as HTMLElement).hidden).toBe(false)
    expect((container.querySelector('[data-runtime-section="http"]') as HTMLElement).hidden).toBe(true)

    // Debug readOnly keeps vertical subcategory tabs interactive while fieldset inputs remain disabled.
    act(() => {
      root.render(
        <ScriptRuntimeSettingsView
          readOnly
          hideSave
          editorMode="debug"
          script={baseScript}
          activeSection="http"
          activeHTTPTransportTab="connection"
          onSelectSection={() => {}}
          onSelectHTTPTransportTab={() => {}}
        />,
      )
    })
    const debugTabs = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(debugTabs.map(tab => tab.textContent)).toEqual(['HTTP connection', 'HTTP timeouts'])
    expect(debugTabs.every(tab => !tab.disabled)).toBe(true)
    expect(container.querySelector<HTMLFieldSetElement>('fieldset.runtime-readonly-fieldset')?.disabled).toBe(true)
  })
})
