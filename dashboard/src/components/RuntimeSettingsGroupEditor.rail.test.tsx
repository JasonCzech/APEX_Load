// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import RuntimeSettingsGroupEditor, { type RuntimeEditorGroup } from './RuntimeSettingsGroupEditor'
import { type ScenarioRuntimeSettingsDraft } from '../types'
import { ALL_RUNTIME_SECTION_PROTOCOLS } from './runtimeSettingsModel'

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
const selectedTab = () => (container.querySelector('[role="tab"][aria-selected="true"]')?.textContent || '').trim()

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
    mount({ groups: [{ name: 'Checkout', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: 'https://example.test' } }], overrideLabel: 'Test override' })
    expect(legend()).toEqual(['Test override', 'Scenario default', 'Script default', 'Engine default'])

    mount({ groups: [{ name: 'Checkout', scriptId: 's1', protocol: 'http' }], overrideLabel: 'Test override' })
    expect(legend()).toEqual(['Test override', 'Scenario default', 'Engine default'])

    mount({ groups: [{ name: 'Scenario defaults', scriptId: 'scenario' }], applicableProtocols: ['http'], overrideLabel: 'Scenario default' })
    expect(legend()).toEqual(['Scenario default', 'Script or engine default'])
    expect(legend()).not.toContain('Session override')

    mount({ groups: [{ name: 'Entry overrides', scriptId: 'plan-entry-overrides' }], applicableProtocols: ALL_RUNTIME_SECTION_PROTOCOLS, overrideLabel: 'Entry override' })
    expect(legend()).toEqual(['Entry override', 'Scenario default', 'Script or engine default'])
  })

  it('finds a field by its on-screen label', () => {
    mount({ groups: [{ name: 'Checkout', scriptId: 's1', protocol: 'http' }] })
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
    act(() => {
      Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!.call(search, 'Maximum redirects')
      search.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(Array.from(container.querySelectorAll('[data-testid="runtime-settings-canonical-groups"] button')).map(button => button.getAttribute('data-canonical-group')))
      .toEqual(['transport_connections'])
  })

  it('numbers the pills a protocol offers consecutively', () => {
    mount({ groups: [{ name: 'Socket', scriptId: 'w1', protocol: 'websocket' }] })
    const numbers = pillNumbers()
    expect(numbers.length).toBeGreaterThan(0)
    expect(numbers).toEqual(numbers.map((_, position) => `${position + 1}.`))
  })

  it('opens on the tab and HTTP sub-tab the host asks for', () => {
    mount({ groups: [{ name: 'Orders SOAP', scriptId: 'soap1', protocol: 'soap' }], initialTab: 'soap' })
    expect(selectedTab()).toBe('SOAP')
    act(() => root.unmount())
    root = createRoot(container)
    mount({ groups: [{ name: 'Checkout', scriptId: 's1', protocol: 'http' }], initialTab: 'http_transport', initialHttpSubTab: 'timeouts' })
    expect(selectedTab()).toBe('HTTP Transport')
    expect(container.querySelector('.http-transport-tabs [aria-selected="true"]')?.textContent).toContain('Timeouts')
  })

  it('brings a shared protocol tab’s sub-group into view from its pill', () => {
    const scrolled: Element[] = []
    Element.prototype.scrollIntoView = function scrollIntoView(this: Element) { scrolled.push(this) }
    mount({ groups: [{ name: 'Orders', scriptId: 'k1', protocol: 'kafka' }] })
    act(() => container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-security_proxy_auth"]')!.click())
    expect(selectedTab()).toBe('Kafka')
    expect(scrolled.some(element => element.getAttribute('data-canonical-group') === 'security_proxy_auth' && element.tagName !== 'BUTTON')).toBe(true)
  })

  it('clears a pinned pill once the user moves away, so coming back shows the derived group', () => {
    mount({ groups: [{ name: 'Orders', scriptId: 'k1', protocol: 'kafka' }] })
    const pill = (id: string) => container.querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${id}"]`)!
    const tab = (label: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(button => (button.textContent || '').trim() === label)!
    act(() => pill('security_proxy_auth').click())
    expect(selectedTab()).toBe('Kafka')
    expect(pill('security_proxy_auth').getAttribute('aria-pressed')).toBe('true')
    act(() => tab('Summary').click())
    act(() => tab('Kafka').click())
    expect(pill('transport_connections').getAttribute('aria-pressed')).toBe('true')
    expect(pill('security_proxy_auth').getAttribute('aria-pressed')).toBe('false')
  })

  // Summary is the opening tab; the protocol tabs resolve every field through
  // the layered resolver, so each must read the row once, not once per field.
  it.each(['Summary', 'HTTP Transport', 'JMS', 'Kafka', 'gRPC'])('reads the row once per render however many paths it lists (%s)', (tabLabel) => {
    const headers: Record<string, string> = {}
    const fields: string[] = []
    for (let index = 0; index < 400; index++) {
      headers[`X-Header-${index}`] = `value-${index}`
      fields.push(`http.default_headers.X-Header-${index}`)
    }
    const draft = { http: { default_headers: headers }, override_fields: fields } as unknown as ScenarioRuntimeSettingsDraft
    const group: RuntimeEditorGroup = { name: 'Entry', scriptId: 'plan-entry-overrides' }
    const props = { groups: [group], overrides: [draft], applicableProtocols: ALL_RUNTIME_SECTION_PROTOCOLS }
    mount(props)
    const tab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(candidate => (candidate.textContent || '').trim() === tabLabel)
    expect(tab).toBeDefined()
    act(() => tab!.click())
    // Cloning the whole listed section (all 400 headers) is the per-query cost;
    // a leaf value clone is cheap. One render rebuilds the row a bounded number
    // of times, not once per listed path or per field control.
    const original = globalThis.structuredClone
    let sectionClones = 0
    vi.spyOn(globalThis, 'structuredClone').mockImplementation(((value: unknown, options?: StructuredSerializeOptions) => {
      if (value && typeof value === 'object' && JSON.stringify(value).includes('X-Header-399')) sectionClones++
      return original(value, options)
    }) as typeof structuredClone)
    mount(props)
    expect(sectionClones).toBeLessThan(10)
  })
})
