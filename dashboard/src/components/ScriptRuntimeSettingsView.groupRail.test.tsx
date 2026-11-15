// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import type { ScriptConfig, ScriptDefinition } from '../types/scripts'
import type { HTTPTransportTabId, RuntimeSettingsSectionId } from './scriptEditorRuntimeSettingsModel'
import { ScriptRuntimeSettingsView } from './ScriptRuntimeSettingsView'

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
    expect(container.querySelector('#runtime-settings-active-heading')?.textContent).toBe(
      'Database Runtime',
    )
    expect(pill('security_proxy_auth')?.getAttribute('aria-pressed')).toBe('true')

    const transportPill = container.querySelector<HTMLButtonElement>(
      '[data-testid="runtime-settings-canonical-group-transport_connections"]',
    )
    act(() => {
      transportPill?.click()
    })
    expect(container.querySelector('#runtime-settings-active-heading')?.textContent).toBe(
      'Database Runtime',
    )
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
    const headings = Array.from(container.querySelectorAll('h5')).map(heading => heading.textContent)
    expect(headings).toContain('WS-Security UsernameToken')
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
    const numbers = Array.from(container.querySelectorAll('.runtime-canonical-group-index')).map(item => item.textContent)
    expect(numbers.length).toBeLessThan(7)
    expect(numbers).toEqual(numbers.map((_, position) => `${position + 1}.`))
  })

  it('highlights Transport & connections when the Kafka tab is open and routes that pill to Kafka', () => {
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
    expect(pill('transport_connections')).toBeTruthy()
    act(() => {
      container.querySelector<HTMLButtonElement>('#runtime-settings-tab-kafka')?.click()
    })
    expect(container.querySelector('#runtime-settings-tab-kafka')?.getAttribute('aria-selected')).toBe('true')
    expect(pill('transport_connections')?.getAttribute('aria-pressed')).toBe('true')
    expect(pill('target_identity')?.getAttribute('aria-pressed')).toBe('false')

    act(() => {
      pill('think_time')?.click()
    })
    act(() => {
      pill('transport_connections')?.click()
    })
    expect(container.querySelector('#runtime-settings-tab-kafka')?.getAttribute('aria-selected')).toBe('true')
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
    ['challenge_delay', 'transport_connections', 'Digest authentication delay (ms)', 'HTTP Transport'],
    ['custom_user_agent', 'protocol_behavior_session', 'Browser', 'Browser Emulation'],
    ['browser_type', 'protocol_behavior_session', 'Browser', 'Browser Emulation'],
    ['network_simulation', 'protocol_behavior_session', 'Network simulation preset', 'Web HTTP/HTML Compatibility'],
  ] as const)('opens the panel that renders the %s search hit', (query, groupId, expectedLabel, expectedHeading) => {
    act(() => {
      root.render(<AuthorView script={baseScript} />)
    })
    typeRailSearch(query)
    expect(visibleGroupIds()).toEqual([groupId])
    act(() => {
      pill(groupId)?.click()
    })
    expect(activeHeading()).toContain(expectedHeading)
    expect(fieldLabels()).toContain(expectedLabel)
    expect(pill(groupId)?.getAttribute('aria-pressed')).toBe('true')
  })

  it('clears a pinned pill once the user moves away, so coming back shows the derived group', () => {
    act(() => {
      root.render(
        <AuthorView
          script={{ ...baseScript, protocol: 'soap', config: { base_url: 'https://soap.example.com', soap: { version: '1.1' } } }}
        />,
      )
    })
    // The SOAP section is shared: the Security pill opens it and stays pressed.
    act(() => {
      pill('security_proxy_auth')?.click()
    })
    expect(pill('security_proxy_auth')?.getAttribute('aria-pressed')).toBe('true')
    act(() => {
      pill('errors_logging_diagnostics')?.click()
    })
    const soapToggle = container.querySelector<HTMLButtonElement>('#runtime-settings-tab-soap')
    expect(soapToggle).toBeTruthy()
    act(() => {
      soapToggle?.click()
    })
    expect(pill('protocol_behavior_session')?.getAttribute('aria-pressed')).toBe('true')
    expect(pill('security_proxy_auth')?.getAttribute('aria-pressed')).toBe('false')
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

})
