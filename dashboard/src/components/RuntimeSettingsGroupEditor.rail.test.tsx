// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import RuntimeSettingsGroupEditor, { type RuntimeEditorGroup } from './RuntimeSettingsGroupEditor'
import { RuntimeCompanionRailContext } from './runtime-settings/RuntimeCompanionRailContext'
import { type RuntimeSettingsOverride, type ScenarioRuntimeSettingsDraft } from '../types'
import { openRuntimeView, shownRuntimeView } from './runtimeTabs/groupEditorTestNavigation'
import { ALL_RUNTIME_SECTION_PROTOCOLS, runtimeOverrideFieldPaths } from './runtimeSettingsModel'
import { CANONICAL_RUNTIME_GROUP_IDS, type CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'
import { RUNTIME_CONFIG_FIELDS, runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import { SCENARIO_BROWSER_CONTROL_PATHS } from './runtimeTabs/scenarioBrowserControls'

// The canonical rail as the scenario, plan-entry and Create Test editors mount
// it: protocol badge, legend, numbering, opening tab and render cost.

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
  vi.restoreAllMocks()
})

type EditorProps = Partial<Parameters<typeof RuntimeSettingsGroupEditor>[0]>

function mount(props: EditorProps & { groups: RuntimeEditorGroup[] }) {
  act(() => root.render(
    <RuntimeSettingsGroupEditor
      focusedIndex={0}
      onFocusChange={() => {}}
      overrides={[]}
      onChange={() => {}}
      onApplyToGroups={() => {}}
      {...props}
    />,
  ))
}

const badge = () => container.querySelector('[data-testid="runtime-editor-protocol-badge"]')?.textContent
const legend = () => Array.from(container.querySelectorAll('[data-testid="runtime-settings-provenance-legend"] li')).map(item => item.textContent)
const pillNumbers = () => Array.from(container.querySelectorAll('.runtime-canonical-group-index')).map(item => item.textContent)

describe('RuntimeSettingsGroupEditor canonical rail', () => {
  it('badges a mount spanning several protocols instead of naming one of them', () => {
    mount({
      groups: [{ name: 'Entry overrides', scriptId: 'plan-entry-overrides' }],
      applicableProtocols: ALL_RUNTIME_SECTION_PROTOCOLS,
      overrideLabel: 'Entry override',
    })
    expect(badge()).toBe('Multiple protocols')

    mount({ groups: [{ name: 'Scenario defaults', scriptId: 'scenario' }], applicableProtocols: ['http', 'http/2'], overrideLabel: 'Scenario default' })
    expect(badge()).not.toBe('Multiple protocols')

    mount({ groups: [{ name: 'Orders', scriptId: 'k1', protocol: 'kafka' }] })
    expect(badge()).toBe('Kafka')
  })

  it('lists only the layers this mount has, in its own words, and never the debug session layer', () => {
    mount({ groups: [{ name: 'Checkout', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: 'https://example.test' } }], overrideLabel: 'Test override', scenarioDefault: {} })
    expect(legend()).toEqual(['Test override', 'Scenario default', 'Script value', 'Engine default'])

    // With no row below this layer, no field can read as Scenario default.
    mount({ groups: [{ name: 'Checkout', scriptId: 's1', protocol: 'http' }], overrideLabel: 'Test override' })
    expect(legend()).toEqual(['Test override', 'Engine default'])

    mount({ groups: [{ name: 'Scenario defaults', scriptId: 'scenario' }], applicableProtocols: ['http'], overrideLabel: 'Scenario default' })
    expect(legend()).toEqual(['Scenario default', 'Script value'])
    expect(legend()).not.toContain('Session override')

    mount({ groups: [{ name: 'Entry overrides', scriptId: 'plan-entry-overrides' }], applicableProtocols: ALL_RUNTIME_SECTION_PROTOCOLS, overrideLabel: 'Entry override', scenarioDefault: { log_level: 'standard' } })
    expect(legend()).toEqual(['Entry override', 'Scenario default', 'Script value'])
  })

  it('finds a field by its on-screen label', () => {
    mount({ groups: [{ name: 'Checkout', scriptId: 's1', protocol: 'http' }] })
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
    act(() => {
      Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!.call(search, 'Maximum redirects')
      search.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(Array.from(container.querySelectorAll('[data-testid="runtime-settings-canonical-groups"] button[data-canonical-group]')).map(button => button.getAttribute('data-canonical-group')))
      .toEqual(['transport_connections'])
  })

  it('numbers every group 1 to 7 and says when one has nothing for the protocol', () => {
    mount({ groups: [{ name: 'Socket', scriptId: 'w1', protocol: 'websocket' }] })
    expect(pillNumbers()).toEqual(['1.', '2.', '3.', '4.', '5.', '6.', '7.'])
    openRuntimeView(container, 'security_proxy_auth')
    expect(container.querySelector('[data-testid="runtime-override-group-empty"]')?.textContent).toBe('No security, proxy & auth settings apply to WebSocket scripts.')
  })

  it('opens on the group the host asks for', () => {
    mount({ groups: [{ name: 'Orders SOAP', scriptId: 'soap1', protocol: 'soap' }], initialView: 'security_proxy_auth' })
    expect(shownRuntimeView(container)).toBe('security_proxy_auth')
    expect(container.querySelector('[data-soap-part="ws_security"]')).toBeTruthy()
    act(() => root.unmount())
    root = createRoot(container)
    mount({ groups: [{ name: 'Checkout', scriptId: 's1', protocol: 'http' }], initialView: 'transport_connections' })
    expect(Array.from(container.querySelectorAll('[data-http-subtab-panel]')).map(panel => panel.getAttribute('data-http-subtab-panel'))).toEqual(['timeouts', 'connection'])
  })

  it('steps heading levels one at a time through every protocol sub-section of a group', () => {
    const skips = () => {
      const levels = Array.from(container.querySelectorAll('h1, h2, h3, h4, h5, h6')).map(heading => ({ level: Number(heading.tagName[1]), text: heading.textContent }))
      return levels.filter((heading, index) => index > 0 && heading.level > levels[index - 1].level + 1)
    }
    for (const protocol of ['kafka', 'jms', 'grpc', 'soap', 'database', 'eventhubs']) {
      mount({ groups: [{ name: 'Orders', scriptId: 'p1', protocol }] })
      for (const id of CANONICAL_RUNTIME_GROUP_IDS) {
        act(() => container.querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${id}"]`)!.click())
        expect([protocol, id, skips()]).toEqual([protocol, id, []])
      }
    }
  })

  it('shows a protocol under each group with that group\'s settings only, and no tab row', () => {
    mount({ groups: [{ name: 'Orders', scriptId: 'k1', protocol: 'kafka' }] })
    const pill = (id: string) => container.querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${id}"]`)!
    const kafkaGroups = () => Array.from(container.querySelectorAll('[data-testid="runtime-kafka-overrides"] [data-canonical-group]')).map(block => block.getAttribute('data-canonical-group'))
    expect(container.querySelector('[role="tab"]')).toBeNull()
    act(() => pill('security_proxy_auth').click())
    expect(pill('security_proxy_auth').getAttribute('aria-pressed')).toBe('true')
    expect(kafkaGroups()).toEqual(['security_proxy_auth'])
    // Inside the Kafka sub-section the protocol name is not repeated: real headings, short labels.
    const headings = Array.from(container.querySelectorAll('[data-testid="runtime-kafka-overrides"] h5')).map(heading => heading.textContent)
    expect(headings).toEqual(expect.arrayContaining(['Security', 'OAuth', 'TLS']))
    expect(Array.from(container.querySelectorAll('[data-testid="runtime-kafka-overrides"] label > span')).map(span => span.textContent)).toContain('Security protocol')
    act(() => pill('transport_connections').click())
    expect(kafkaGroups()).toEqual(['transport_connections'])
    expect(pill('security_proxy_auth').getAttribute('aria-pressed')).toBe('false')
    // Summary has its own entry; while it shows, no group pill is pressed.
    openRuntimeView(container, 'summary')
    expect(container.querySelector('.runtime-override-summary')).toBeTruthy()
    expect(pill('transport_connections').getAttribute('aria-pressed')).toBe('false')
  })

  const largeLayer = () => {
    const headers: Record<string, string> = {}
    const fields: string[] = []
    for (let index = 0; index < 400; index++) {
      headers[`X-Header-${index}`] = `value-${index}`
      fields.push(`http.default_headers.X-Header-${index}`)
    }
    return { http: { default_headers: headers }, override_fields: fields } as unknown as ScenarioRuntimeSettingsDraft
  }
  const countSectionClones = (render: () => void) => {
    // Cloning the whole listed section (all 400 headers) is the per-query cost;
    // a leaf value clone is cheap.
    const original = globalThis.structuredClone
    let sectionClones = 0
    vi.spyOn(globalThis, 'structuredClone').mockImplementation(((value: unknown, options?: StructuredSerializeOptions) => {
      if (value && typeof value === 'object' && JSON.stringify(value).includes('X-Header-399')) sectionClones++
      return original(value, options)
    }) as typeof structuredClone)
    render()
    vi.restoreAllMocks()
    return sectionClones
  }
  const scriptedHttpGroup: RuntimeEditorGroup = { name: 'Checkout', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: 'https://example.test', http: { default_headers: { Existing: 'kept' } } } }

  // Summary is the opening view; the groups resolve every field through the
  // layered resolver, so each must read the row once, not once per field.
  it.each(['summary', 'protocol_behavior_session', 'transport_connections', 'target_identity', 'security_proxy_auth'] as const)('reads the row once per render however many paths it lists (%s)', (view) => {
    const scope = { groups: [{ name: 'Entry', scriptId: 'plan-entry-overrides' }], overrides: [largeLayer()], applicableProtocols: ALL_RUNTIME_SECTION_PROTOCOLS, initialView: view }
    mount(scope)
    expect(countSectionClones(() => mount(scope))).toBeLessThan(10)
    // A group with its own HTTP script reads its row as cheaply.
    const scripted = { groups: [scriptedHttpGroup], overrides: [largeLayer()], initialView: view }
    act(() => root.unmount())
    root = createRoot(container)
    mount(scripted)
    expect(countSectionClones(() => mount(scripted))).toBeLessThan(10)
  })

  it('lays a large scenario-default layer over the script once, not on every keystroke', () => {
    const scenarioDefault = largeLayer() as unknown as RuntimeSettingsOverride
    const props = { groups: [scriptedHttpGroup], overrides: [undefined], scenarioDefault, initialView: 'protocol_behavior_session' as const }
    mount(props)
    // A keystroke re-renders the editor with the same scenario default: its
    // readers clone the layer a fixed number of times (6), and laying it over
    // the script again would add two more (and one per listed path before the
    // apply model read the layer once).
    const keystroke = { ...props, overrides: [{ think_time: { mean_ms: 10 }, override_fields: ['think_time.mean_ms'] } as unknown as ScenarioRuntimeSettingsDraft] }
    expect(countSectionClones(() => mount(keystroke))).toBeLessThanOrEqual(6)
  })
  // A database script's driver and a network script's target are target
  // settings of their protocol: the scenario editor shows them in the
  // protocol's sub-section of Target & identity (Author keeps them on Script
  // configuration), and a search hit opens that group with the field focused.
  it.each([
    ['database', 'Database driver', 'database.driver', { database: { driver: 'sqlite', dsn: ':memory:' } }],
    ['network', 'Target host', 'network.host', { network: { subprotocol: 'tcp', host: 'h', port: 1 } }],
    ['network', 'Target port', 'network.port', { network: { subprotocol: 'tcp', host: 'h', port: 1 } }],
    ['network', 'Network subprotocol', 'network.subprotocol', { network: { subprotocol: 'tcp', host: 'h', port: 1 } }],
  ] as const)('opens the %s search hit %s in the group that renders it', (protocol, label, path, config) => {
    mount({ groups: [{ name: 'G', scriptId: 's1', protocol, scriptConfig: { base_url: '', ...config } as never }] })
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
    act(() => {
      Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!.call(search, label)
      search.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const visible = Array.from(container.querySelectorAll('[data-testid="runtime-settings-canonical-groups"] button[data-canonical-group]')).map(button => button.getAttribute('data-canonical-group'))
    expect(visible).toEqual(['target_identity'])
    act(() => container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-target_identity"]')!.click())
    const field = container.querySelector(`[data-override-path="${path}"]`)
    expect(field?.closest('[data-override-panel]')?.getAttribute('data-override-panel')).toBe(protocol)
    expect(document.activeElement?.closest('[data-override-path]')?.getAttribute('data-override-path')).toBe(path)
  })

  const typeSearch = (value: string) => {
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
    act(() => {
      Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!.call(search, value)
      search.dispatchEvent(new Event('input', { bubbles: true }))
    })
  }
  const searchHits = () => Array.from(container.querySelectorAll('[data-testid="runtime-settings-canonical-groups"] button[data-canonical-group]')).map(button => button.getAttribute('data-canonical-group'))
  const browserGroup: RuntimeEditorGroup = { name: 'Storefront', scriptId: 's1', protocol: 'browser', scriptConfig: { base_url: 'https://shop.example.test', browser: { engine: 'chromium' } } }
  const javaGroup: RuntimeEditorGroup = { name: 'Java', scriptId: 's1', protocol: 'java_vuser', scriptConfig: { base_url: '', java_vuser: { enabled: true } } as never }

  // Every control the editor renders sits in the group the catalog files its
  // setting under: the Playwright browser's settings span five groups and the
  // Java VUser section two.
  const placementMounts: Array<[string, EditorProps & { groups: RuntimeEditorGroup[] }]> = [
    ['browser', { groups: [browserGroup] }],
    ['java_vuser', { groups: [javaGroup] }],
    ['plan-entry scope', { groups: [{ name: 'Entry', scriptId: 'plan-entry-overrides' }], applicableProtocols: ALL_RUNTIME_SECTION_PROTOCOLS }],
  ]
  it.each(placementMounts)('renders every %s setting in the group the catalog files it under', (_name, props) => {
    mount({ overrides: [undefined], ...props })
    const shownIn: Record<string, string[]> = {}
    for (const groupId of CANONICAL_RUNTIME_GROUP_IDS) {
      openRuntimeView(container, groupId)
      container.querySelectorAll('[data-runtime-view] [data-override-path], [data-runtime-view] [data-catalog-path]').forEach(element => {
        const path = (element.getAttribute('data-override-path') ?? element.getAttribute('data-catalog-path')!).replace(/^config\./, '')
        if (!(shownIn[path] ??= []).includes(groupId)) shownIn[path].push(groupId)
      })
    }
    const misplaced = Object.entries(shownIn).flatMap(([path, groups]) => {
      const group = runtimeConfigField(`config.${path}`)?.group
      return group && !groups.includes(group) ? [`${path}: catalog ${group}, shown in ${groups.join('/')}`] : []
    })
    expect(misplaced).toEqual([])
  })

  it.each(SCENARIO_BROWSER_CONTROL_PATHS)('opens the browser search hit %s in the group that renders it', (path) => {
    mount({ groups: [browserGroup], overrides: [undefined] })
    const field = runtimeConfigField(`config.${path}`)!
    typeSearch(field.label)
    expect(searchHits()).toContain(field.group)
    act(() => container.querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${field.group}"]`)!.click())
    expect(shownRuntimeView(container)).toBe(field.group)
    expect(container.querySelector(`[data-runtime-view] [data-override-path="${path}"]`)).toBeTruthy()
  })

  it('offers no search hit for a browser setting it has no control for, and lists its override in its group', () => {
    const scenarioPaths = RUNTIME_CONFIG_FIELDS
      .filter(field => field.path.startsWith('config.browser.') && field.scopes.includes('scenario'))
      .map(field => field.path.replace(/^config\./, ''))
      .filter(path => !SCENARIO_BROWSER_CONTROL_PATHS.includes(path))
    expect(scenarioPaths).toContain('browser.session.preflight_url')
    mount({ groups: [browserGroup], overrides: [undefined] })
    typeSearch(runtimeConfigField('config.browser.session.preflight_url')!.label)
    expect(searchHits()).toEqual([])

    const row = { browser: { session: { preflight_url: 'https://shop.example.test/health' } }, override_fields: ['browser.session.preflight_url'] } as unknown as ScenarioRuntimeSettingsDraft
    act(() => root.unmount())
    root = createRoot(container)
    mount({ groups: [browserGroup], overrides: [row] })
    const securityPill = container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-security_proxy_auth"]')!
    expect(securityPill.textContent).toContain('1 override')
    act(() => securityPill.click())
    expect(container.querySelector('[data-runtime-view] [data-override-panel="browser"] [data-override-path="browser.session.preflight_url"]')).toBeTruthy()
    openRuntimeView(container, 'protocol_behavior_session')
    expect(container.querySelector('[data-runtime-view] [data-override-path="browser.session.preflight_url"]')).toBeNull()
  })

  it('moves focus to the group it opens when a pill stands for no particular field', () => {
    mount({ groups: [{ name: 'Checkout', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: 'https://example.test' } }], overrideLabel: 'Test override' })
    const pill = container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-security_proxy_auth"]')!
    pill.focus()
    act(() => pill.click())
    const view = container.querySelector<HTMLElement>('[data-runtime-view]')!
    expect(view.getAttribute('data-runtime-view')).toBe('security_proxy_auth')
    expect(document.activeElement).toBe(view)
    expect(view.getAttribute('aria-label')).toBe('Security, proxy & auth')
    expect(view.tabIndex).toBe(-1)
    // The Summary entry lands on its view too.
    act(() => container.querySelector<HTMLButtonElement>('[data-testid="runtime-editor-summary-entry"]')!.click())
    expect(document.activeElement).toBe(container.querySelector('[data-runtime-view="summary"]'))
  })

  it('opens the JVM sharing search hit in Transport & connections with the choice on screen', () => {
    mount({ groups: [javaGroup], overrides: [undefined] })
    typeSearch('JVM sharing mode')
    expect(searchHits()).toEqual(['transport_connections'])
    act(() => container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-transport_connections"]')!.click())
    expect(container.querySelector('[data-runtime-view] [role="radiogroup"][aria-label="JVM sharing"]')).toBeTruthy()
    expect(document.activeElement?.closest('[role="radiogroup"]')?.getAttribute('aria-label')).toBe('JVM sharing')
    typeSearch('')
    openRuntimeView(container, 'protocol_behavior_session')
    expect(container.querySelector('[data-runtime-view] [role="radiogroup"][aria-label="JVM sharing"]')).toBeNull()
    expect(container.querySelector('[data-runtime-view] [role="radiogroup"][aria-label="Java VM selection"]')).toBeTruthy()
  })

  it('shows an overridden JVM sharing once, as its control with a reset, beside the Java override banner', () => {
    const row = { java_vuser: { jvm_sharing: 'shared', vusers_per_jvm: 10 }, override_fields: ['java_vuser.jvm_sharing', 'java_vuser.vusers_per_jvm'] } as unknown as ScenarioRuntimeSettingsDraft
    const onChange = vi.fn()
    mount({ groups: [javaGroup], overrides: [row], onChange })
    const transportPill = container.querySelector('[data-testid="runtime-settings-canonical-group-transport_connections"]')!
    expect(transportPill.textContent).toContain('2 overrides')
    openRuntimeView(container, 'transport_connections')
    const view = container.querySelector('[data-runtime-view]')!
    expect(view.querySelector('[data-testid="runtime-override-panel-list"]')).toBeNull()
    const sharing = view.querySelector('[data-override-path="java_vuser.jvm_sharing"]')!
    expect(sharing.querySelector('[role="radiogroup"][aria-label="JVM sharing"]')).toBeTruthy()
    expect(view.querySelector('.runtime-override-active-banner')?.textContent).toContain("Overriding the script's Java VUser settings")
    act(() => sharing.querySelector<HTMLButtonElement>('.runtime-override-reset')!.click())
    expect(runtimeOverrideFieldPaths(onChange.mock.calls[onChange.mock.calls.length - 1][0][0])).toEqual([])
  })

  it.each<[string, object, CanonicalRuntimeGroupId, string]>([
    ['a whole v1 browser section', { browser_config: { engine: 'webkit', capture_screenshots: 'off' } }, 'protocol_behavior_session', 'browser'],
    ['a browser struct path', { browser_config: { review_policy: { allow_review_required: true, allow_reviewed_javascript: true } }, override_fields: ['browser.review_policy'] }, 'security_proxy_auth', 'browser.review_policy'],
  ])('counts %s on the pill of the group that lists it', (_name, row, groupId, path) => {
    mount({ groups: [browserGroup], overrides: [row as unknown as ScenarioRuntimeSettingsDraft] })
    const counted = CANONICAL_RUNTIME_GROUP_IDS.flatMap(id => {
      const title = container.querySelector(`[data-testid="runtime-settings-canonical-group-overrides-${id}"]`)?.getAttribute('title')
      return title ? title.split(', ').map(entry => `${id}:${entry}`) : []
    })
    expect(counted).toEqual([`${groupId}:${path}`])
    openRuntimeView(container, groupId)
    expect(container.querySelector(`[data-runtime-view] [data-override-path="${path}"]`)).toBeTruthy()
  })

  it('lays a scenario default rebuilt with the same content on each render over the script once', () => {
    const props = { groups: [scriptedHttpGroup], overrides: [undefined], scenarioDefault: largeLayer() as unknown as RuntimeSettingsOverride, initialView: 'protocol_behavior_session' as const }
    mount(props)
    // Hosts (the scenario builder, Create Test) build the row afresh on every
    // render; equal content must not lay it over the script again.
    const keystroke = { ...props, scenarioDefault: largeLayer() as unknown as RuntimeSettingsOverride, overrides: [{ think_time: { mean_ms: 10 }, override_fields: ['think_time.mean_ms'] } as unknown as ScenarioRuntimeSettingsDraft] }
    expect(countSectionClones(() => mount(keystroke))).toBeLessThanOrEqual(6)
  })
})

describe('rail search on a JMS group', () => {
  it('does not offer the broker provider, which the override editor does not render', () => {
    mount({ groups: [{ name: 'Orders', scriptId: 'j1', protocol: 'jms-solace' }] })
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
    act(() => {
      Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!.call(search, 'JMS broker provider')
      search.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(container.querySelectorAll('[data-testid="runtime-settings-canonical-groups"] button[data-canonical-group]')).toHaveLength(0)
  })
})

describe('compact chrome, subtab sync, and companion rail context', () => {
  const railHttpGroup: RuntimeEditorGroup = {
    name: 'Checkout',
    scriptId: 's-http',
    protocol: 'http',
    scriptConfig: {
      base_url: 'https://shop.example.test',
      think_time: { type: 'exponential', min_ms: 500, max_ms: 2000 },
      http: { tls: { insecure_skip_verify: true } },
    } as never,
  }

  it('renders scopeSelectorControl inside compact header, marks heading sr-only, and notifies onActiveViewChange', () => {
    const onActiveViewChange = vi.fn()
    mount({
      groups: [railHttpGroup],
      compactChrome: true,
      scopeSelectorControl: (
        <label className="scenario-field">
          <span>Runtime scope</span>
          <select aria-label="Runtime scope" defaultValue="scenario"><option value="scenario">Scenario defaults</option></select>
        </label>
      ),
      onActiveViewChange,
    })

    const compactHeader = container.querySelector('.runtime-canonical-header-compact')
    expect(compactHeader).toBeTruthy()
    expect(compactHeader?.querySelector('select[aria-label="Runtime scope"]')).toBeTruthy()
    expect(container.querySelector('h2.sr-only, h3.sr-only, h4.sr-only')?.textContent).toContain('Per-group runtime overrides')
    expect(compactHeader?.querySelector('[data-testid="runtime-editor-mode-badge"]')?.textContent).toBe('Runtime overrides')
    expect(onActiveViewChange).toHaveBeenCalledWith('summary')

    openRuntimeView(container, 'errors_logging_diagnostics')
    expect(onActiveViewChange).toHaveBeenLastCalledWith('errors_logging_diagnostics')
  })

  it('suppresses static prose inside RuntimeCompanionRailContext while preserving read-only meta strip and alerts', () => {
    const onActiveViewChange = vi.fn()
    act(() => root.render(
      <RuntimeCompanionRailContext.Provider value={true}>
        <RuntimeSettingsGroupEditor
          groups={[railHttpGroup]}
          focusedIndex={0}
          onFocusChange={() => {}}
          overrides={[undefined]}
          onChange={() => {}}
          onApplyToGroups={() => {}}
          compactChrome
          onActiveViewChange={onActiveViewChange}
        />
      </RuntimeCompanionRailContext.Provider>,
    ))

    openRuntimeView(container, 'run_logic_pacing')
    expect(container.textContent).not.toContain('TPS sets the group iteration rate')
    expect(container.textContent).not.toContain('Applies in every pacing mode')
    expect(container.textContent).not.toContain("Preserved from the script's source")
    expect(container.textContent).not.toContain('Run logic blocks are read-only here')
    const strip = container.querySelector('.runtime-readonly-meta-strip')
    expect(strip).toBeTruthy()
    expect(strip?.querySelector('[data-testid="run-logic-block-scheduling-preserved"]')).toBeTruthy()
    expect(strip?.querySelector('[data-testid="run-logic-action-sequence-preserved"]')).toBeTruthy()
    expect(strip?.querySelector('[data-testid="run-logic-blocks-summary"]')).toBeTruthy()

    openRuntimeView(container, 'think_time')
    expect(container.textContent).not.toContain('Exponential draws stop at')
    expect(container.querySelector('[data-testid="think-time-exponential-cap-help"]')?.textContent).toContain('Cap: 8000 ms (8 s)')

    openRuntimeView(container, 'errors_logging_diagnostics')
    expect(container.querySelector('[data-testid="retry-on-hint"]')).toBeNull()
    expect(container.textContent).not.toContain('Promote only non-sensitive categories.')

    openRuntimeView(container, 'security_proxy_auth')
    expect(container.querySelector('[data-testid="tls-skip-verify-warning"]')).toBeTruthy()
  })
})
