// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import RuntimeSettingsGroupEditor, { type RuntimeEditorGroup } from './RuntimeSettingsGroupEditor'
import { CANONICAL_RUNTIME_GROUP_IDS } from './runtime-settings/canonicalRuntimeTaxonomy'
import { allRuntimePanelLabels, findInRuntimeGroups, openRuntimePanel, runtimeLabelVariants, shownRuntimePanels, shownRuntimeView } from './runtimeTabs/groupEditorTestNavigation'
import { type RuntimeSettingsOverride, type ScenarioRuntimeSettingsDraft } from '../types'
import { type ScriptConfig } from '../types/scripts'
import { ALL_RUNTIME_SECTION_PROTOCOLS, effectiveRuntimeValue, runtimeDraftFromOverride } from './runtimeSettingsModel'
import { buildRuntimeSettingsPayload } from './scenarioPayloadUtils'
import { runtimeConfigField } from '../types/generated/runtimeConfigCatalog'

// Phase 4B: the native protocol override tabs (kafka, jms, eventhubs, grpc,
// database, network, appium, java_http), the complete websocket section and
// the Java Env timeouts and delimiters, with the step-2 patterns: three-state
// booleans, provenance badges, Reset to inherited, masked secrets and
// override_fields partial writes.

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root
let latest: ScenarioRuntimeSettingsDraft | undefined

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
  latest = undefined
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

interface HarnessProps {
  group: RuntimeEditorGroup
  initial?: ScenarioRuntimeSettingsDraft
  scenarioDefault?: RuntimeSettingsOverride
  engineDefaults?: ScriptConfig
  overrideLabel?: string
  scenarioDefaultLabel?: string
  applicableProtocols?: string[]
  scopeUsesLLMActions?: boolean
  scopeUsesWebSocketSteps?: boolean
}

function Harness({ group, initial, scenarioDefault, engineDefaults, overrideLabel, scenarioDefaultLabel, applicableProtocols, scopeUsesLLMActions, scopeUsesWebSocketSteps }: HarnessProps) {
  const [draft, setDraft] = useState<ScenarioRuntimeSettingsDraft | undefined>(initial)
  return (
    <RuntimeSettingsGroupEditor
      groups={[group]}
      focusedIndex={0}
      onFocusChange={() => {}}
      scenarioDefault={scenarioDefault}
      engineDefaults={engineDefaults}
      overrides={[draft]}
      overrideLabel={overrideLabel}
      scenarioDefaultLabel={scenarioDefaultLabel}
      applicableProtocols={applicableProtocols}
      scopeUsesLLMActions={scopeUsesLLMActions}
      scopeUsesWebSocketSteps={scopeUsesWebSocketSteps}
      onChange={(_, next) => {
        latest = next
        setDraft(next)
      }}
      onApplyToGroups={() => {}}
    />
  )
}

function mount(props: HarnessProps) {
  act(() => root.render(<Harness {...props} />))
}

function payload() {
  return latest ? buildRuntimeSettingsPayload(latest) : undefined
}

function clickTab(label: string) {
  openRuntimePanel(container, label)
}



function control<T extends HTMLElement>(labelText: string, selector: string): T {
  const names = runtimeLabelVariants(labelText)
  const label = findInRuntimeGroups(container, () => Array.from(container.querySelectorAll('label')).find(candidate =>
    Array.from(candidate.querySelectorAll(':scope > span')).some(span => names.includes((span.textContent || '').trim())),
  ))
  const found = label?.querySelector(selector) as T | null
  if (!found) throw new Error(`control not found for label: ${labelText}`)
  return found
}

function fieldFor(path: string): HTMLElement {
  const found = findInRuntimeGroups(container, () => container.querySelector<HTMLElement>(`.runtime-override-field[data-override-path="${path}"]`))
  if (!found) throw new Error(`override field not found: ${path}`)
  return found
}

function badgeText(path: string): string {
  return (fieldFor(path).querySelector('.runtime-field-provenance')?.textContent || '').trim()
}

function resetButton(path: string): HTMLButtonElement | null {
  return fieldFor(path).querySelector('.runtime-override-reset')
}

function setSelect(select: HTMLSelectElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')!.set!
  act(() => {
    setter.call(select, value)
    select.dispatchEvent(new Event('change', { bubbles: true }))
  })
}

function setInput(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
  act(() => {
    setter.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

/** Types `text` one character at a time, as a user does: each keystroke appends to what the control now shows. */
function typeInto(element: HTMLInputElement | HTMLTextAreaElement, text: string) {
  const proto = element instanceof HTMLTextAreaElement ? window.HTMLTextAreaElement.prototype : window.HTMLInputElement.prototype
  const setter = Object.getOwnPropertyDescriptor(proto, 'value')!.set!
  for (const char of text) {
    act(() => {
      setter.call(element, element.value + char)
      element.dispatchEvent(new Event('input', { bubbles: true }))
    })
  }
}

function blur(element: HTMLElement) {
  act(() => element.dispatchEvent(new FocusEvent('focusout', { bubbles: true })))
}

function click(element: Element) {
  act(() => element.dispatchEvent(new MouseEvent('click', { bubbles: true })))
}

function button(text: string): HTMLButtonElement {
  const found = findInRuntimeGroups(container, () => Array.from(container.querySelectorAll('button')).find(b => (b.textContent || '').trim() === text))
  if (!found) throw new Error(`button not found: ${text}`)
  return found as HTMLButtonElement
}


const KAFKA_GROUP: RuntimeEditorGroup = {
  name: 'Orders stream',
  scriptId: 'k1',
  protocol: 'kafka',
  scriptConfig: {
    base_url: '',
    kafka: {
      brokers: ['k1.example.test:9092'],
      topic: 'orders',
      acks: 'all',
      sasl_mechanism: 'plain',
      sasl_password: 'script-literal',
      properties: { 'client.rack': 'east', 'request.timeout.ms': '30000' },
      mock: true,
    },
  },
}

const JMS_GROUP: RuntimeEditorGroup = {
  name: 'Solace orders',
  scriptId: 'j1',
  protocol: 'jms-solace',
  scriptConfig: { base_url: '', jms: { provider: 'solace', properties: { 'client.vpn': 'east', 'request.timeout': '30000' } } },
}

const GRPC_GROUP: RuntimeEditorGroup = {
  name: 'Orders RPC',
  scriptId: 'g1',
  protocol: 'grpc',
  scriptConfig: { base_url: '', grpc: { metadata: { authorization: 'Bearer script-token', 'x-trace': '1' } } },
}

function optionByText(select: HTMLSelectElement, text: string): HTMLOptionElement {
  const option = Array.from(select.options).find(candidate => (candidate.textContent || '').trim() === text)
  if (!option) throw new Error(`option not found: ${text}`)
  return option
}

function lastRow() {
  return payload()
}

describe('RuntimeSettingsGroupEditor protocol override tabs', () => {
  it('shows each protocol tab only for its protocol, and at scenario level when any group runs it', () => {
    mount({ group: KAFKA_GROUP })
    const tabs = () => allRuntimePanelLabels(container)
    expect(tabs()).toContain('Kafka')
    expect(tabs()).not.toContain('JMS')
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: { name: 'Solace', scriptId: 'j1', protocol: 'jms-solace' } })
    expect(tabs()).toContain('JMS')
    expect(tabs()).not.toContain('Kafka')
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: { name: 'Scenario defaults', scriptId: 'scenario' }, applicableProtocols: ['http', 'kafka', 'grpc', 'websocket'], overrideLabel: 'Scenario default' })
    expect(tabs()).toEqual(expect.arrayContaining(['Kafka', 'gRPC', 'WebSocket']))
    expect(tabs()).not.toContain('Database')
  })

  it('offers property analytics to a gRPC group without HTTP-only exchange capture', () => {
    mount({ group: { name: 'gRPC', scriptId: 'g1', protocol: 'grpc' } })
    clickTab('Error handling')
    const legends = Array.from(container.querySelectorAll('legend')).map(legend => (legend.textContent || '').trim())
    expect(legends).toContain('Response property analytics')
    const labels = Array.from(container.querySelectorAll('label')).map(label => (label.textContent || '').trim())
    expect(labels.some(text => text.startsWith('Exchange capture'))).toBe(false)
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: { name: 'HTTP', scriptId: 'h1', protocol: 'http' } })
    clickTab('Error handling')
    expect(Array.from(container.querySelectorAll('label')).some(label => (label.textContent || '').trim().startsWith('Exchange capture'))).toBe(true)
  })

  it('offers the WebSocket tab to an HTTP group whose script runs ws_* steps', () => {
    const tabs = () => allRuntimePanelLabels(container)
    mount({ group: { name: 'HTTP', scriptId: 'h1', protocol: 'http', scriptActions: [{ name: 'home', type: 'request', method: 'GET', target: '/' }] } })
    expect(tabs()).not.toContain('WebSocket')
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: { name: 'HTTP socket', scriptId: 'h2', protocol: 'http', scriptActions: [{ name: 'open', type: 'ws_connect', target: '/socket' }] } })
    expect(tabs()).toContain('WebSocket')
    clickTab('WebSocket')
    expect(findInRuntimeGroups(container, () => container.textContent?.includes('Reconnect') || null)).toBe(true)
  })

  it('offers the WebSocket tab to an HTTP scope whose groups run ws_* steps, and where the steps are unknown', () => {
    const tabs = () => allRuntimePanelLabels(container)
    const remount = (props: HarnessProps) => {
      act(() => root.unmount())
      root = createRoot(container)
      mount(props)
    }
    const scope = { name: 'Scenario defaults', scriptId: 'scenario' }
    mount({ group: scope, applicableProtocols: ['http'], scopeUsesWebSocketSteps: true, overrideLabel: 'Scenario default' })
    expect(tabs()).toContain('WebSocket')
    clickTab('WebSocket')
    expect(findInRuntimeGroups(container, () => container.textContent?.includes('Reconnect') || null)).toBe(true)
    remount({ group: scope, applicableProtocols: ['http'], scopeUsesWebSocketSteps: false, overrideLabel: 'Scenario default' })
    expect(tabs()).not.toContain('WebSocket')
    // A scope mount that cannot see its groups' steps offers the section.
    remount({ group: scope, applicableProtocols: ['http', 'kafka'], overrideLabel: 'Scenario default' })
    expect(tabs()).toContain('WebSocket')
    // A per-group mount without the script's steps (a run dialog) offers it too.
    remount({ group: { name: 'HTTP', scriptId: 'h1', protocol: 'http' } })
    expect(tabs()).toContain('WebSocket')
  })

  it('gives a group on a versioned HTTP alias (http/2) the same tabs as an http group', () => {
    const tabs = () => allRuntimePanelLabels(container)
    mount({ group: { name: 'HTTP', scriptId: 'h1', protocol: 'http' } })
    const httpTabs = tabs()
    expect(httpTabs).toEqual(expect.arrayContaining(['HTTP transport', 'Browser emulation', 'Web/HTTP']))
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: { name: 'HTTP/2', scriptId: 'h2', protocol: 'http/2' } })
    expect(tabs()).toEqual(httpTabs)
  })

  it('writes only the edited leaf, with provenance and Reset to inherited', () => {
    mount({ group: KAFKA_GROUP })
    clickTab('Kafka')
    expect(badgeText('kafka.topic')).toBe('Script value')
    expect(resetButton('kafka.topic')).toBeNull()
    expect(control<HTMLInputElement>('Default Kafka topic', 'input').placeholder).toBe('Inherit (orders)')
    setInput(control<HTMLInputElement>('Default Kafka topic', 'input'), 'payments')
    expect(lastRow()).toEqual({ kafka: { topic: 'payments' }, override_fields: ['kafka.topic'] })
    expect(badgeText('kafka.topic')).toBe('Group override')
    setSelect(control<HTMLSelectElement>('Producer acknowledgement level', 'select'), 'leader')
    expect(lastRow()).toEqual({ kafka: { topic: 'payments', acks: 'leader' }, override_fields: ['kafka.topic', 'kafka.acks'] })
    click(resetButton('kafka.topic')!)
    expect(lastRow()).toEqual({ kafka: { acks: 'leader' }, override_fields: ['kafka.acks'] })
  })

  it('offers Inherit, Enabled and Disabled for plain booleans', () => {
    mount({ group: KAFKA_GROUP })
    clickTab('Kafka')
    const mock = control<HTMLSelectElement>('Use in-memory mock Kafka broker', 'select')
    expect(mock.options[0].textContent).toBe('Inherit (Enabled)')
    setSelect(mock, 'false')
    // The server drops false (omitempty) and keeps the listed path.
    expect(lastRow()).toEqual({ kafka: { mock: false }, override_fields: ['kafka.mock'] })
    expect(control<HTMLSelectElement>('Use in-memory mock Kafka broker', 'select').value).toBe('false')
    // A stored row the server returned without the false value still reads as Disabled.
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: KAFKA_GROUP, initial: runtimeDraftFromOverride({ override_fields: ['kafka.mock'] }) })
    clickTab('Kafka')
    expect(control<HTMLSelectElement>('Use in-memory mock Kafka broker', 'select').value).toBe('false')
    setSelect(control<HTMLSelectElement>('Use in-memory mock Kafka broker', 'select'), '')
    expect(latest).toBeUndefined()
  })

  it('keeps a stored SASL password masked, sends it back unchanged and clears it on request', () => {
    const initial = runtimeDraftFromOverride({ kafka: { sasl_password: '[REDACTED]', topic: 'payments' }, override_fields: ['kafka.sasl_password', 'kafka.topic'] })
    mount({ group: KAFKA_GROUP, initial })
    clickTab('Kafka')
    const password = control<HTMLInputElement>('SASL password', 'input')
    expect(password.type).toBe('password')
    expect(password.value).toBe('')
    expect(password.placeholder).toBe('Stored secret (unchanged)')
    setInput(control<HTMLInputElement>('Default Kafka topic', 'input'), 'refunds')
    expect(lastRow()).toEqual({ kafka: { sasl_password: '[REDACTED]', topic: 'refunds' }, override_fields: ['kafka.sasl_password', 'kafka.topic'] })
    click(button('Clear stored secret'))
    expect(lastRow()).toEqual({ kafka: { sasl_password: '', topic: 'refunds' }, override_fields: ['kafka.sasl_password', 'kafka.topic'] })
  })

  it('never shows the script credential value, only that a lower layer sets one', () => {
    mount({ group: KAFKA_GROUP })
    clickTab('Kafka')
    expect(container.innerHTML).not.toContain('script-literal')
    expect(control<HTMLInputElement>('SASL password', 'input').placeholder).toBe('Inherit (set by the script or scenario)')
  })

  it('says a credential secret name replaces the script password for the run', () => {
    mount({ group: KAFKA_GROUP })
    clickTab('Kafka')
    expect(fieldFor('kafka.sasl_password_secret').querySelector('[data-credential-source-hint]')).toBeNull()
    setInput(control<HTMLInputElement>('SASL password secret name', 'input'), 'KAFKA_PW')
    expect(fieldFor('kafka.sasl_password_secret').querySelector('[data-credential-source-hint]')?.textContent)
      .toBe('Replaces the SASL password from the layers below for this run.')
    expect(lastRow()).toEqual({ kafka: { sasl_password_secret: 'KAFKA_PW' }, override_fields: ['kafka.sasl_password_secret'] })
  })

  it('flags a literal typed into a secret-name field', () => {
    mount({ group: KAFKA_GROUP })
    clickTab('Kafka')
    setInput(control<HTMLInputElement>('SASL password secret name', 'input'), 'hunter2 with spaces')
    expect(fieldFor('kafka.sasl_password_secret').querySelector('[role="alert"]')?.textContent).toContain('Name a secret')
    setInput(control<HTMLInputElement>('SASL password secret name', 'input'), 'KAFKA_PW')
    expect(fieldFor('kafka.sasl_password_secret').querySelector('[role="alert"]')).toBeNull()
    expect(lastRow()).toEqual({ kafka: { sasl_password_secret: 'KAFKA_PW' }, override_fields: ['kafka.sasl_password_secret'] })
  })

  it('says the JMS CA certificate secret takes a secret name, not a CA path or PEM', () => {
    mount({ group: JMS_GROUP })
    clickTab('JMS')
    setInput(control<HTMLInputElement>('JMS CA certificate secret', 'input'), '/etc/ssl/broker-ca.pem')
    const alert = fieldFor('jms.tls.ca_cert_secret').querySelector('[role="alert"]')?.textContent ?? ''
    expect(alert).toContain('not a CA certificate path or PEM')
    expect(alert).not.toContain('Credentials store')
    setInput(control<HTMLInputElement>('JMS CA certificate secret', 'input'), 'BROKER_CA')
    expect(fieldFor('jms.tls.ca_cert_secret').querySelector('[role="alert"]')).toBeNull()
  })

  it('edits a map key by key and removes an inherited key with an empty listed path', () => {
    mount({ group: JMS_GROUP })
    clickTab('JMS')
    const vpn = container.querySelector('input[aria-label="JMS connection properties client.vpn value"]') as HTMLInputElement
    setInput(vpn, 'west')
    expect(lastRow()).toEqual({ jms: { properties: { 'client.vpn': 'west' } }, override_fields: ['jms.properties.client.vpn'] })
    click(container.querySelector('button[aria-label="Remove JMS connection properties request.timeout"]')!)
    expect(lastRow()).toEqual({
      jms: { properties: { 'client.vpn': 'west' } },
      override_fields: ['jms.properties.client.vpn', 'jms.properties.request.timeout'],
    })
    // Per-key paths render inside the map control, not in the panel list.
    expect(container.querySelector('[data-testid="runtime-override-panel-list"]')).toBeNull()
    expect(container.querySelector('input[aria-label="JMS connection properties request.timeout value"]')).toBeNull()
  })

  it('lets the Kafka properties editor only remove inherited keys, never add or edit one', () => {
    mount({ group: KAFKA_GROUP })
    clickTab('Kafka')
    const editor = fieldFor('kafka.properties')
    // The engine refuses generic Kafka properties, so no control can add one.
    expect(Array.from(editor.querySelectorAll('button')).map(b => (b.textContent || '').trim())).not.toContain('Add entry')
    expect(editor.querySelector('input[aria-label="New Additional Kafka client properties key"]')).toBeNull()
    expect(editor.textContent).toContain('do not run as written')
    expect(editor.textContent).toContain('use its typed field')
    const rack = editor.querySelector('input[aria-label="Additional Kafka client properties client.rack value"]') as HTMLInputElement
    expect(rack.readOnly).toBe(true)
    setInput(rack, 'west')
    expect(latest).toBeUndefined()
    click(editor.querySelector('button[aria-label="Remove Additional Kafka client properties request.timeout.ms"]')!)
    expect(lastRow()).toEqual({ override_fields: ['kafka.properties.request.timeout.ms'] })
  })

  it('shows a whole v1 section in the panel list with its own reset', () => {
    mount({ group: KAFKA_GROUP, initial: runtimeDraftFromOverride({ kafka: { topic: 'v1-topic' } }) })
    clickTab('Kafka')
    // A v1 section replaces the script section whole, so the script's acks no
    // longer apply: the field reads as set by this layer with no value, not Inherit.
    expect(control<HTMLSelectElement>('Producer acknowledgement level', 'select').selectedOptions[0].textContent).toBe('Not set')
    expect(control<HTMLInputElement>('Default Kafka topic', 'input').value).toBe('v1-topic')
    const list = container.querySelector('[data-testid="runtime-override-panel-list"]')
    expect(list?.querySelector('[data-override-path="kafka"]')).not.toBeNull()
    click(list!.querySelector('button')!)
    expect(latest).toBeUndefined()
  })

  it('shows websocket reconnect inheriting on when no layer sets it', () => {
    mount({ group: { name: 'Socket', scriptId: 'w1', protocol: 'websocket', scriptConfig: { base_url: '', websocket: { read_timeout_ms: 15000 } } } })
    clickTab('WebSocket')
    expect(control<HTMLSelectElement>('Reconnect on unexpected close', 'select').options[0].textContent).toBe('Inherit (Enabled)')
  })

  it('edits every websocket field as its own listed path', () => {
    mount({ group: { name: 'Socket', scriptId: 'w1', protocol: 'websocket', scriptConfig: { base_url: '', websocket: { read_timeout_ms: 15000, reconnect: true } } } })
    clickTab('WebSocket')
    expect(control<HTMLInputElement>('WebSocket read timeout (ms)', 'input').placeholder).toBe('Inherit (15000)')
    setInput(control<HTMLInputElement>('WebSocket write timeout (ms)', 'input'), '2000')
    setInput(control<HTMLInputElement>('Maximum WebSocket message size (bytes)', 'input'), '4096')
    setInput(control<HTMLInputElement>('WebSocket subprotocol', 'input'), 'graphql-ws')
    setInput(control<HTMLInputElement>('WebSocket Origin header', 'input'), 'https://app.example.test')
    setSelect(control<HTMLSelectElement>('Enable per-message deflate compression', 'select'), 'true')
    setSelect(control<HTMLSelectElement>('Reconnect on unexpected close', 'select'), 'false')
    // The tab holds the whole section; the compact callback row beside the tabs is not repeated in it.
    expect(Array.from(container.querySelectorAll('label > span')).filter(span => /callback/i.test(span.textContent || '')).map(span => span.textContent)).toEqual(['Callback dispatch interval (ms)'])
    expect(lastRow()).toEqual({
      websocket: { write_timeout_ms: 2000, max_message_size: 4096, subprotocol: 'graphql-ws', origin: 'https://app.example.test', compression: true, reconnect: false },
      override_fields: ['websocket.write_timeout_ms', 'websocket.max_message_size', 'websocket.subprotocol', 'websocket.origin', 'websocket.compression', 'websocket.reconnect'],
    })
  })

  it('offers only the SQLite and PostgreSQL (pgx) database drivers', () => {
    mount({ group: { name: 'Ledger', scriptId: 'd1', protocol: 'database', scriptConfig: { base_url: '', database: { driver: 'sqlite' } } } })
    clickTab('Database')
    const driver = control<HTMLSelectElement>('Database driver', 'select')
    expect(Array.from(driver.options).map(option => option.value)).toEqual(['', 'sqlite', 'postgres'])
    expect(driver.options[0].textContent).toBe('Inherit (SQLite (in-memory))')
    expect(control<HTMLInputElement>('Database connection string (DSN)', 'input').type).toBe('password')
  })

  it('shows the Java Env timeouts the runner uses when nothing sets them', () => {
    mount({ group: { name: 'Plain Java', scriptId: 'jv', protocol: 'java_vuser', scriptConfig: { base_url: '' } } })
    clickTab('Java VUser')
    // pkg/protocol/java_vuser: actions default to 30 s; the JVM start has no limit.
    expect(control<HTMLInputElement>('Java action timeout (ms)', 'input').placeholder).toBe('Inherit (30000)')
    expect(control<HTMLInputElement>('JVM startup timeout (ms)', 'input').placeholder).toBe('Inherit (not set)')
    expect(fieldFor('java_vuser.startup_timeout_ms').textContent).toContain('no startup limit')
  })

  it('does not offer the JMS broker provider, which the script protocol fixes', () => {
    mount({ group: JMS_GROUP })
    clickTab('JMS')
    expect(container.querySelector('.runtime-override-field[data-override-path="jms.provider"]')).toBeNull()
    expect(container.textContent).not.toContain('JMS broker provider')
    expect(container.textContent).not.toContain('Azure Service Bus')
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: { name: 'Scenario defaults', scriptId: 'scenario' }, applicableProtocols: ['jms-solace', 'jms-ibmmq'], overrideLabel: 'Scenario default' })
    clickTab('JMS')
    expect(container.textContent).not.toContain('JMS broker provider')
  })

  it('says the Solace message VPN applies only with the sidecar adapter', () => {
    mount({ group: JMS_GROUP })
    clickTab('JMS')
    const help = fieldFor('jms.message_vpn').querySelector('[data-testid="protocol-override-help-jms.message_vpn"]')
    expect(help?.textContent).toContain('properties.adapter=sidecar')
    expect(help?.textContent).toContain('SNI')
  })

  it('pins the parameter delimiters together and resets both', () => {
    mount({ group: { name: 'Legacy Java', scriptId: 'jv', protocol: 'java_vuser', scriptConfig: { base_url: '', java_vuser: { action_timeout_ms: 60000 } } } })
    clickTab('Java VUser')
    setInput(control<HTMLInputElement>('JVM startup timeout (ms)', 'input'), '45000')
    expect(lastRow()).toEqual({ java_vuser: { startup_timeout_ms: 45000 }, override_fields: ['java_vuser.startup_timeout_ms'] })
    expect(control<HTMLInputElement>('Java action timeout (ms)', 'input').placeholder).toBe('Inherit (60000)')
    setInput(control<HTMLInputElement>('Parameter left delimiter', 'input'), '<<')
    expect(lastRow()).toEqual({
      java_vuser: { startup_timeout_ms: 45000, param_left_brace: '<<', param_right_brace: '}' },
      override_fields: ['java_vuser.startup_timeout_ms', 'java_vuser.param_left_brace', 'java_vuser.param_right_brace'],
    })
    click(resetButton('java_vuser.param_right_brace')!)
    expect(lastRow()).toEqual({ java_vuser: { startup_timeout_ms: 45000 }, override_fields: ['java_vuser.startup_timeout_ms'] })
  })

  it('clears both parameter delimiters together with Override with no value', () => {
    mount({ group: { name: 'LR Java', scriptId: 'jv', protocol: 'java_vuser', scriptConfig: { base_url: '', java_vuser: { param_left_brace: '<<', param_right_brace: '>>' } } } })
    clickTab('Java VUser')
    const clear = Array.from(fieldFor('java_vuser.param_left_brace').querySelectorAll('button')).find(b => (b.textContent || '').trim() === 'Override with no value')
    expect(clear).toBeDefined()
    click(clear!)
    const row = lastRow()
    expect(row?.override_fields).toEqual(['java_vuser.param_left_brace', 'java_vuser.param_right_brace'])
    expect(row?.java_vuser?.param_left_brace ?? '').toBe('')
    expect(row?.java_vuser?.param_right_brace ?? '').toBe('')
    // Typing a delimiter again re-pins the cleared partner at the script's value, never one empty and one set.
    typeInto(control<HTMLInputElement>('Parameter left delimiter', 'input'), '[')
    expect(lastRow()?.java_vuser).toEqual({ param_left_brace: '[', param_right_brace: '>>' })
  })

  it('edits an Appium capability with its JSON type and keeps a masked capability unchanged', () => {
    const group: RuntimeEditorGroup = { name: 'Device', scriptId: 'a1', protocol: 'appium', scriptConfig: { base_url: '', appium: { capabilities: { platformName: 'iOS' } } } }
    mount({ group, initial: runtimeDraftFromOverride({ appium: { capabilities: { 'browserstack.key': '[REDACTED]' } }, override_fields: ['appium.capabilities.browserstack.key'] }) })
    clickTab('Appium')
    const masked = container.querySelector('input[aria-label="Desired device capabilities browserstack.key value"]') as HTMLInputElement
    expect(masked.value).toBe('')
    expect(masked.placeholder).toBe('Stored secret (unchanged)')
    setInput(container.querySelector('input[aria-label="New Desired device capabilities key"]') as HTMLInputElement, 'appium:newCommandTimeout')
    setInput(container.querySelector('input[aria-label="New Desired device capabilities value"]') as HTMLInputElement, '120')
    setSelect(container.querySelector('select[aria-label="New Desired device capabilities value type"]') as HTMLSelectElement, 'json')
    click(button('Add entry'))
    expect(lastRow()).toEqual({
      appium: { capabilities: { 'browserstack.key': '[REDACTED]', 'appium:newCommandTimeout': 120 } },
      override_fields: ['appium.capabilities.browserstack.key', 'appium.capabilities.appium:newCommandTimeout'],
    })
  })

  it('says which targets Apply to groups skipped for a credential broker list', () => {
    const groups: RuntimeEditorGroup[] = [KAFKA_GROUP, { ...KAFKA_GROUP, name: 'Refunds stream', scriptId: 'k2' }]
    act(() => root.render(
      <RuntimeSettingsGroupEditor
        groups={groups}
        focusedIndex={0}
        onFocusChange={() => {}}
        overrides={[undefined, undefined]}
        onChange={() => {}}
        onApplyToGroups={() => ({ missingSOAPCredentialTargets: [], uncopyableCredentialTargets: [{ target: 1, paths: ['kafka.brokers'] }] })}
      />,
    ))
    click(button('Apply to groups…'))
    click(container.querySelector('.runtime-apply-target input')!)
    click(button('Apply'))
    const notice = container.querySelector('[data-testid="runtime-apply-notice"]')?.textContent ?? ''
    expect(notice).toContain('Not applied to Refunds stream')
    // One setting reads in the singular, by the label the editor shows.
    expect(notice).toContain('Bootstrap broker addresses carries a credential, which is never copied between groups')
    expect(notice).not.toContain('kafka.brokers')
  })

  it('says which targets kept their own exchange capture after Apply to groups', () => {
    const groups: RuntimeEditorGroup[] = [{ name: 'Checkout', scriptId: 'h1', protocol: 'http' }, { name: 'Pricing RPC', scriptId: 'g1', protocol: 'grpc' }]
    act(() => root.render(
      <RuntimeSettingsGroupEditor
        groups={groups}
        focusedIndex={0}
        onFocusChange={() => {}}
        overrides={[undefined, undefined]}
        onChange={() => {}}
        onApplyToGroups={() => ({ missingSOAPCredentialTargets: [], exchangeCaptureNotCopiedTargets: [1] })}
      />,
    ))
    click(button('Apply to groups…'))
    click(container.querySelector('.runtime-apply-target input')!)
    click(button('Apply'))
    const notice = container.querySelector('[data-testid="runtime-apply-notice"]')?.textContent ?? ''
    expect(notice).toContain('Exchange capture not copied to Pricing RPC')
  })

  it('shows a map key the scenario default sets key by key as inherited (Scenario default)', () => {
    const scenarioDefault = { kafka: { properties: { a: '1' } }, override_fields: ['kafka.properties.a'] } as RuntimeSettingsOverride
    mount({ group: KAFKA_GROUP, scenarioDefault })
    clickTab('Kafka')
    const a = container.querySelector('input[aria-label="Additional Kafka client properties a value"]') as HTMLInputElement | null
    expect(a?.value).toBe('1')
    // The script's keys still show beside it, and the map reads as the scenario default's.
    expect(container.querySelector('input[aria-label="Additional Kafka client properties client.rack value"]')).not.toBeNull()
    expect(badgeText('kafka.properties')).toBe('Scenario default')
    // Removing the inherited key lists it with no value, not a reset.
    click(container.querySelector('button[aria-label="Remove Additional Kafka client properties a"]')!)
    expect(lastRow()).toEqual({ override_fields: ['kafka.properties.a'] })
  })

  it('keeps each typed line of a list field, so a second broker can be typed', () => {
    mount({ group: KAFKA_GROUP })
    clickTab('Kafka')
    const brokers = control<HTMLTextAreaElement>('Bootstrap broker addresses', 'textarea')
    typeInto(brokers, 'k1:9092\n')
    expect(brokers.value).toBe('k1:9092\n')
    typeInto(brokers, 'k2:9092')
    expect(lastRow()).toEqual({ kafka: { brokers: ['k1:9092', 'k2:9092'] }, override_fields: ['kafka.brokers'] })
    blur(brokers)
    expect(brokers.value).toBe('k1:9092\nk2:9092')
  })

  it('keeps a capability typed like a number as a string (platformVersion 17.0)', () => {
    const group: RuntimeEditorGroup = { name: 'Device', scriptId: 'a1', protocol: 'appium', scriptConfig: { base_url: '', appium: { capabilities: { 'appium:platformVersion': '16.4', 'appium:newCommandTimeout': 60 } } } }
    mount({ group })
    clickTab('Appium')
    const version = container.querySelector('input[aria-label="Desired device capabilities appium:platformVersion value"]') as HTMLInputElement
    act(() => {
      Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!.call(version, '')
      version.dispatchEvent(new Event('input', { bubbles: true }))
    })
    typeInto(version, '17.0')
    expect(version.value).toBe('17.0')
    expect(lastRow()).toEqual({ appium: { capabilities: { 'appium:platformVersion': '17.0' } }, override_fields: ['appium.capabilities.appium:platformVersion'] })
    // A numeric capability keeps its number type.
    const timeout = container.querySelector('input[aria-label="Desired device capabilities appium:newCommandTimeout value"]') as HTMLInputElement
    typeInto(timeout, '0')
    expect(lastRow()?.appium?.capabilities?.['appium:newCommandTimeout']).toBe(600)
    // A new entry is text unless JSON is picked.
    setInput(container.querySelector('input[aria-label="New Desired device capabilities key"]') as HTMLInputElement, 'appium:udid')
    setInput(container.querySelector('input[aria-label="New Desired device capabilities value"]') as HTMLInputElement, '00008030')
    click(button('Add entry'))
    expect(lastRow()?.appium?.capabilities?.['appium:udid']).toBe('00008030')
  })

  it('keeps a decimal point typed into a numeric capability (12.5)', () => {
    const group: RuntimeEditorGroup = { name: 'Device', scriptId: 'a1', protocol: 'appium', scriptConfig: { base_url: '', appium: { capabilities: { 'appium:newCommandTimeout': 60 } } } }
    mount({ group })
    clickTab('Appium')
    const timeout = container.querySelector('input[aria-label="Desired device capabilities appium:newCommandTimeout value"]') as HTMLInputElement
    setInput(timeout, '')
    typeInto(timeout, '12.5')
    expect(timeout.value).toBe('12.5')
    expect(timeout.getAttribute('aria-invalid')).toBeNull()
    expect(lastRow()?.appium?.capabilities?.['appium:newCommandTimeout']).toBe(12.5)
    blur(timeout)
    expect(timeout.value).toBe('12.5')
  })

  it('shows a removed inherited map key with Reset to inherited', () => {
    mount({ group: KAFKA_GROUP })
    clickTab('Kafka')
    click(container.querySelector('button[aria-label="Remove Additional Kafka client properties request.timeout.ms"]')!)
    const removed = container.querySelector('[data-override-path="kafka.properties.request.timeout.ms"]')
    expect(removed?.textContent).toContain('Removed')
    click(container.querySelector('button[aria-label="Reset to inherited (Additional Kafka client properties request.timeout.ms)"]')!)
    expect(latest).toBeUndefined()
    expect((container.querySelector('input[aria-label="Additional Kafka client properties request.timeout.ms value"]') as HTMLInputElement).value).toBe('30000')
  })

  it('offers only client_credentials for the Kafka OAuth mode', () => {
    mount({ group: KAFKA_GROUP })
    clickTab('Kafka')
    const mode = control<HTMLSelectElement>('Kafka OAuth mode', 'select')
    expect(Array.from(mode.options).map(option => option.value)).toEqual(['', 'client_credentials'])
  })

  it('shows gRPC reflection as inherited Disabled, the engine default', () => {
    mount({ group: { name: 'Orders RPC', scriptId: 'g1', protocol: 'grpc', scriptConfig: { base_url: '' } } })
    clickTab('gRPC')
    expect(control<HTMLSelectElement>('Use gRPC server reflection', 'select').options[0].textContent).toBe('Inherit (Disabled)')
  })

  it('overrides an inherited Kafka profile back to none (plain Kafka), distinct from Inherit', () => {
    const group: RuntimeEditorGroup = { ...KAFKA_GROUP, scriptConfig: { base_url: '', kafka: { profile: 'eventhubs', serialization: 'avro', sasl_mechanism: 'oauthbearer' } } }
    mount({ group })
    clickTab('Kafka')
    const profile = control<HTMLSelectElement>('Kafka broker profile', 'select')
    expect(profile.options[0].textContent).toBe('Inherit (Azure Event Hubs Kafka endpoint)')
    setSelect(profile, optionByText(profile, 'Standard Kafka').value)
    expect(lastRow()?.override_fields).toEqual(['kafka.profile'])
    expect(lastRow()?.kafka?.profile ?? '').toBe('')
    const reread = control<HTMLSelectElement>('Kafka broker profile', 'select')
    expect(reread.selectedOptions[0].textContent).toBe('Standard Kafka')
    expect(badgeText('kafka.profile')).toBe('Group override')
    setSelect(control<HTMLSelectElement>('Record value serialization', 'select'), optionByText(control<HTMLSelectElement>('Record value serialization', 'select'), 'Raw bytes').value)
    setSelect(control<HTMLSelectElement>('SASL authentication mechanism', 'select'), optionByText(control<HTMLSelectElement>('SASL authentication mechanism', 'select'), 'None').value)
    expect(lastRow()?.override_fields).toEqual(['kafka.profile', 'kafka.serialization', 'kafka.sasl_mechanism'])
    // Inherit still resets the path.
    setSelect(control<HTMLSelectElement>('Kafka broker profile', 'select'), '')
    expect(lastRow()?.override_fields).toEqual(['kafka.serialization', 'kafka.sasl_mechanism'])
  })

  it('reads a stored listed-with-no-value select as the explicit none choice', () => {
    mount({ group: KAFKA_GROUP, initial: runtimeDraftFromOverride({ override_fields: ['kafka.isolation_level'] }) })
    clickTab('Kafka')
    expect(control<HTMLSelectElement>('Consumer transaction isolation level', 'select').selectedOptions[0].textContent).toBe('Default')
  })

  it('clears an inherited Kafka transactional ID with Override with no value', () => {
    const group: RuntimeEditorGroup = { ...KAFKA_GROUP, scriptConfig: { base_url: '', kafka: { transactional_id: 'orders-tx', schema: '{"type":"string"}' } } }
    mount({ group })
    clickTab('Kafka')
    const field = fieldFor('kafka.transactional_id')
    const clear = Array.from(field.querySelectorAll('button')).find(b => (b.textContent || '').trim() === 'Override with no value')
    expect(clear).toBeDefined()
    click(clear!)
    expect(lastRow()?.override_fields).toEqual(['kafka.transactional_id'])
    expect(lastRow()?.kafka?.transactional_id ?? '').toBe('')
    const input = control<HTMLInputElement>('Producer transactional ID', 'input')
    expect(input.value).toBe('')
    expect(input.placeholder).toBe('No value (overrides inherited)')
    // Typing and erasing returns to the chosen clear, not to inherit.
    typeInto(input, 'x')
    expect(lastRow()?.kafka?.transactional_id).toBe('x')
    setInput(control<HTMLInputElement>('Producer transactional ID', 'input'), '')
    expect(lastRow()?.override_fields).toEqual(['kafka.transactional_id'])
    expect(lastRow()?.kafka?.transactional_id ?? '').toBe('')
    // The textarea field offers the same explicit clear.
    const schemaClear = Array.from(fieldFor('kafka.schema').querySelectorAll('button')).find(b => (b.textContent || '').trim() === 'Override with no value')
    click(schemaClear!)
    expect(lastRow()?.override_fields).toEqual(['kafka.transactional_id', 'kafka.schema'])
  })

  it('erasing a typed value on an inheriting text field returns it to inherit', () => {
    mount({ group: KAFKA_GROUP })
    clickTab('Kafka')
    const topic = control<HTMLInputElement>('Default Kafka topic', 'input')
    typeInto(topic, 'p')
    expect(lastRow()).toEqual({ kafka: { topic: 'p' }, override_fields: ['kafka.topic'] })
    setInput(control<HTMLInputElement>('Default Kafka topic', 'input'), '')
    expect(latest).toBeUndefined()
  })

  it('types a credential-named map value in a password input with the mask lifecycle', () => {
    mount({ group: GRPC_GROUP })
    clickTab('gRPC')
    const auth = container.querySelector('input[aria-label="Default gRPC metadata authorization value"]') as HTMLInputElement
    expect(auth.type).toBe('password')
    expect((container.querySelector('input[aria-label="Default gRPC metadata x-trace value"]') as HTMLInputElement).type).toBe('text')
    // A new entry under a credential key is typed hidden too.
    const newValue = () => container.querySelector('input[aria-label="New Default gRPC metadata value"]') as HTMLInputElement
    expect(newValue().type).toBe('text')
    setInput(container.querySelector('input[aria-label="New Default gRPC metadata key"]') as HTMLInputElement, 'x-api-key')
    expect(newValue().type).toBe('password')
    act(() => root.unmount())
    root = createRoot(container)
    // A stored masked JMS property keeps its mask until replaced; erasing restores it.
    mount({ group: JMS_GROUP, initial: runtimeDraftFromOverride({ jms: { properties: { password: '[REDACTED]' } }, override_fields: ['jms.properties.password'] }) })
    clickTab('JMS')
    const password = container.querySelector('input[aria-label="JMS connection properties password value"]') as HTMLInputElement
    expect(password.type).toBe('password')
    expect(password.placeholder).toBe('Stored secret (unchanged)')
    typeInto(password, 'ab')
    expect(lastRow()?.jms?.properties?.password).toBe('ab')
    setInput(container.querySelector('input[aria-label="JMS connection properties password value"]') as HTMLInputElement, '')
    expect(lastRow()?.jms?.properties?.password).toBe('[REDACTED]')
    // An Appium device-cloud key capability is hidden as well.
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: { name: 'Device', scriptId: 'a1', protocol: 'appium', scriptConfig: { base_url: '', appium: { capabilities: { 'browserstack.key': 'k', platformName: 'iOS' } } } } })
    clickTab('Appium')
    expect((container.querySelector('input[aria-label="Desired device capabilities browserstack.key value"]') as HTMLInputElement).type).toBe('password')
    expect((container.querySelector('input[aria-label="Desired device capabilities platformName value"]') as HTMLInputElement).type).toBe('text')
  })

  // Java over HTTP runs on the HTTP transport, so its Transport group shows the HTTP panel.
  it.each([
    ['kafka', 'kafka'],
    ['jms-solace', 'jms'],
    ['eventhubs', 'eventhubs'],
    ['grpc', 'grpc'],
    ['database', 'database'],
    ['network', 'network'],
    ['appium', 'appium'],
    ['java_http', 'http'],
  ])('shows the %s transport settings under Transport & connections', (protocol, panel) => {
    const group: RuntimeEditorGroup = { name: `${protocol} group`, scriptId: protocol, protocol }
    const pill = (id: string) => container.querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${id}"]`)!
    mount({ group })
    act(() => pill('transport_connections').click())
    expect(shownRuntimeView(container)).toBe('transport_connections')
    expect(shownRuntimePanels(container)).toContain(panel)
    expect(pill('transport_connections').getAttribute('aria-pressed')).toBe('true')
    expect(pill('target_identity').getAttribute('aria-pressed')).toBe('false')
    // Inside its group a protocol's sub-section holds only that group's fields.
    const groups = Array.from(container.querySelectorAll('[data-override-panel] [data-canonical-group]')).map(block => block.getAttribute('data-canonical-group'))
    expect(groups.every(groupId => groupId === 'transport_connections')).toBe(true)
  })

  it.each([
    ['kafka', 'kafka', 'Kafka'],
    ['jms-solace', 'jms', 'JMS'],
    ['eventhubs', 'eventhubs', 'Event Hubs'],
    ['grpc', 'grpc', 'gRPC'],
    ['database', 'database', 'Database'],
    ['network', 'network', 'Network'],
    ['appium', 'appium', 'Appium'],
    ['java_http', 'java_http', 'Java over HTTP'],
    ['websocket', 'websocket', 'WebSocket'],
  ])('shows each %s override field under the canonical group of its catalog row', (protocol, section, tabLabel) => {
    mount({ group: { name: `${protocol} group`, scriptId: protocol, protocol } })
    expect(allRuntimePanelLabels(container)).toContain(tabLabel)
    const problems: string[] = []
    let fields = 0
    for (const groupId of CANONICAL_RUNTIME_GROUP_IDS) {
      openRuntimePanel(container, groupId)
      const tab = container.querySelector(`[data-testid="runtime-${section}-overrides"]`)
      for (const element of Array.from(tab?.querySelectorAll('.runtime-override-field[data-override-path]') ?? [])) {
        fields++
        const path = element.getAttribute('data-override-path')!
        const catalogGroup = runtimeConfigField(path)?.group
        const rendered = element.closest('[data-canonical-group]')?.getAttribute('data-canonical-group')
        if (catalogGroup !== rendered || rendered !== groupId) problems.push(`${path}: shown in ${groupId} under ${rendered}, catalog group ${catalogGroup}`)
      }
    }
    expect(fields).toBeGreaterThan(0)
    expect(problems).toEqual([])
  })

  it('offers the native protocol tabs in a plan entry editor', () => {
    mount({ group: { name: 'Entry overrides', scriptId: 'plan-entry-overrides' }, applicableProtocols: [...ALL_RUNTIME_SECTION_PROTOCOLS], overrideLabel: 'Entry override' })
    expect(allRuntimePanelLabels(container)).toEqual(expect.arrayContaining(['Kafka', 'JMS', 'Event Hubs', 'gRPC', 'Database', 'Network', 'Appium', 'Java over HTTP']))
  })

  it('reads the inherited protocol values through the shared resolver (guard)', () => {
    const scenarioDefault = { kafka: { topic: 'scenario-topic' }, override_fields: ['kafka.topic'] } as RuntimeSettingsOverride
    const engineDefaults = { base_url: '', kafka: { timeout_ms: 30000, client_id: 'engine-client' } }
    mount({ group: KAFKA_GROUP, scenarioDefault, engineDefaults })
    clickTab('Kafka')
    const layers = { scenario: scenarioDefault, script: KAFKA_GROUP.scriptConfig, engine: engineDefaults }
    const cases: Array<[string, string, string]> = [
      ['kafka.topic', 'Default Kafka topic', 'Scenario default'],
      ['kafka.client_id', 'Kafka client ID', 'Engine default'],
    ]
    for (const [path, label, badge] of cases) {
      const resolved = effectiveRuntimeValue(path, layers)
      expect([path, control<HTMLInputElement>(label, 'input').placeholder]).toEqual([path, `Inherit (${String(resolved.value)})`])
      expect([path, badgeText(path)]).toEqual([path, badge])
    }
  })

  it('keeps the tab free of its own layer resolution (guard)', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const source = readFileSync(`${cwd}/src/components/runtimeTabs/ProtocolOverrideTab.tsx`, 'utf8') as string
    // The host hands the tab inherited/effective sections resolved by the shared
    // model (materializeRuntimeSettingsForApply + overlayRuntimeOverrideSection);
    // the tab never reads a layer itself.
    for (const forbidden of ['scriptConfig', 'engineDefaults', 'scenarioDefault', 'materializeRuntimeSettingsForApply', 'runtimeOverrideFromScriptConfig', 'overlayRuntimeOverrideSection', 'resolveRuntimeRowsValue']) {
      expect([forbidden, source.includes(forbidden)]).toEqual([forbidden, false])
    }
  })
})

describe('RuntimeSettingsGroupEditor protocol override tabs (round-4 fixes)', () => {
  it('keeps a lower-layer key cleared when removing a key of a map the row lists whole', () => {
    const group: RuntimeEditorGroup = { name: 'Orders RPC', scriptId: 'g1', protocol: 'grpc', scriptConfig: { base_url: '', grpc: { metadata: { b: '2' } } } }
    // A v1 row (or Apply to groups) lists grpc.metadata whole with {a}, clearing the script's b.
    mount({ group, initial: runtimeDraftFromOverride({ grpc: { metadata: { a: '1' } }, override_fields: ['grpc.metadata'] }) })
    clickTab('gRPC')
    click(container.querySelector('button[aria-label="Remove Default gRPC metadata a"]')!)
    expect(lastRow()).toEqual({ override_fields: ['grpc.metadata.b'] })
    expect(effectiveRuntimeValue('grpc.metadata', { group: latest, script: group.scriptConfig }).value ?? {}).toEqual({})
  })

  it('keeps the partner delimiter override while one delimiter is backspaced to empty and retyped', () => {
    mount({
      group: { name: 'LR Java', scriptId: 'jv', protocol: 'java_vuser', scriptConfig: { base_url: '', java_vuser: { param_left_brace: '{', param_right_brace: '}' } } },
      initial: runtimeDraftFromOverride({ java_vuser: { param_left_brace: '<%', param_right_brace: '%>' }, override_fields: ['java_vuser.param_left_brace', 'java_vuser.param_right_brace'] }),
    })
    clickTab('Java VUser')
    const left = control<HTMLInputElement>('Parameter left delimiter', 'input')
    setInput(left, '<')
    setInput(left, '')
    expect(lastRow()?.java_vuser?.param_right_brace).toBe('%>')
    typeInto(control<HTMLInputElement>('Parameter left delimiter', 'input'), '[')
    expect(lastRow()?.java_vuser).toEqual({ param_left_brace: '[', param_right_brace: '%>' })
  })

  it('never pins an empty partner delimiter when a lower layer cleared the pair', () => {
    mount({
      group: { name: 'LR Java', scriptId: 'jv', protocol: 'java_vuser', scriptConfig: { base_url: '', java_vuser: { param_left_brace: '<<', param_right_brace: '>>' } } },
      scenarioDefault: { java_vuser: { param_left_brace: '', param_right_brace: '' }, override_fields: ['java_vuser.param_left_brace', 'java_vuser.param_right_brace'] } as RuntimeSettingsOverride,
    })
    clickTab('Java VUser')
    typeInto(control<HTMLInputElement>('Parameter left delimiter', 'input'), '<')
    expect(lastRow()?.java_vuser).toEqual({ param_left_brace: '<', param_right_brace: '}' })
  })

  it('returns an inherited masked map credential to inheriting when typed text is erased', () => {
    mount({
      group: JMS_GROUP,
      scenarioDefault: { jms: { properties: { password: '[REDACTED]' } }, override_fields: ['jms.properties.password'] } as RuntimeSettingsOverride,
    })
    clickTab('JMS')
    const password = () => container.querySelector('input[aria-label="JMS connection properties password value"]') as HTMLInputElement
    expect(password().placeholder).toBe('Stored secret (unchanged)')
    typeInto(password(), 'a')
    expect(lastRow()?.jms?.properties?.password).toBe('a')
    setInput(password(), '')
    expect(lastRow()?.override_fields ?? []).not.toContain('jms.properties.password')
    expect(lastRow()?.jms?.properties?.password).toBeUndefined()
  })

  it('restores a masked secret name when typed text is erased', () => {
    mount({ group: KAFKA_GROUP, initial: runtimeDraftFromOverride({ kafka: { sasl_password_secret: '[REDACTED]' }, override_fields: ['kafka.sasl_password_secret'] }) })
    clickTab('Kafka')
    const input = () => control<HTMLInputElement>('SASL password secret name', 'input')
    expect(input().placeholder).toBe('Stored value (unchanged)')
    typeInto(input(), 'x')
    expect(lastRow()?.kafka?.sasl_password_secret).toBe('x')
    setInput(input(), '')
    expect(lastRow()).toEqual({ kafka: { sasl_password_secret: '[REDACTED]' }, override_fields: ['kafka.sasl_password_secret'] })
  })

  it('offers no java_http value the embedded validator rejects, but lets a stored one be cleared', () => {
    const group: RuntimeEditorGroup = { name: 'Java RMI', scriptId: 'jh', protocol: 'java_http', scriptConfig: { base_url: 'https://java.example.test', java_http: { request_mapping: { id: '$.id' } } } }
    mount({ group, initial: runtimeDraftFromOverride({ java_http: { object_schema: 'com.example.Order' }, override_fields: ['java_http.object_schema'] }) })
    clickTab('Java over HTTP')
    const schema = control<HTMLSelectElement>('Java object class or schema', 'select')
    expect(Array.from(schema.options).map(option => option.textContent)).toEqual([
      'Inherit (not set)', 'Override with no value', 'com.example.Order (stored value, not supported here)',
    ])
    expect(schema.value).toBe('com.example.Order')
    const extractor = control<HTMLSelectElement>('Default response extractor type', 'select')
    expect(Array.from(extractor.options).map(option => option.textContent)).toEqual(['Inherit (not set)', 'Override with no value'])
    // Request mapping only removes what a lower layer supplies.
    expect(container.querySelector('input[aria-label="New Request field mapping key"]')).toBeNull()
    expect((container.querySelector('input[aria-label="Request field mapping id value"]') as HTMLInputElement).readOnly).toBe(true)
    setSelect(schema, '')
    expect(lastRow()?.override_fields ?? []).not.toContain('java_http.object_schema')
  })

  it('drops the partner delimiter it pinned when the typed delimiter is erased back to inherit', () => {
    mount({ group: { name: 'LR Java', scriptId: 'jv', protocol: 'java_vuser', scriptConfig: { base_url: '', java_vuser: { param_left_brace: '{', param_right_brace: '}' } } } })
    clickTab('Java VUser')
    const left = () => control<HTMLInputElement>('Parameter left delimiter', 'input')
    typeInto(left(), '[')
    expect(lastRow()?.java_vuser).toEqual({ param_left_brace: '[', param_right_brace: '}' })
    setInput(left(), '')
    expect((lastRow()?.override_fields ?? []).filter(path => path.startsWith('java_vuser.param_'))).toEqual([])
    expect(lastRow()?.java_vuser?.param_right_brace).toBeUndefined()
  })

  it('keeps a partner delimiter the user edited after the auto-pin when the typed one is erased', () => {
    mount({ group: { name: 'LR Java', scriptId: 'jv', protocol: 'java_vuser', scriptConfig: { base_url: '', java_vuser: { param_left_brace: '{', param_right_brace: '}' } } } })
    clickTab('Java VUser')
    const left = () => control<HTMLInputElement>('Parameter left delimiter', 'input')
    const right = () => control<HTMLInputElement>('Parameter right delimiter', 'input')
    typeInto(left(), '[')
    blur(left())
    setInput(right(), ']')
    blur(right())
    setInput(left(), '')
    expect(lastRow()?.java_vuser?.param_right_brace).toBe(']')
  })

  it('shows the Event Hubs profile defaults as the inherited Kafka security protocol, SASL mechanism and username', () => {
    const group: RuntimeEditorGroup = { ...KAFKA_GROUP, scriptConfig: { base_url: '', kafka: { profile: 'eventhubs', topic: 'orders' } } }
    mount({ group })
    clickTab('Kafka')
    expect(control<HTMLSelectElement>('Kafka security protocol', 'select').options[0].textContent).toBe('Inherit (SASL SSL)')
    expect(control<HTMLSelectElement>('SASL authentication mechanism', 'select').options[0].textContent).toBe('Inherit (PLAIN)')
    expect(control<HTMLInputElement>('SASL username', 'input').placeholder).toBe('Inherit ($ConnectionString)')
    // Leaving the profile at this layer brings back the plain Kafka defaults.
    const profile = control<HTMLSelectElement>('Kafka broker profile', 'select')
    setSelect(profile, optionByText(profile, 'Standard Kafka').value)
    expect(control<HTMLSelectElement>('Kafka security protocol', 'select').options[0].textContent).toBe('Inherit (Plaintext)')
    expect(control<HTMLSelectElement>('SASL authentication mechanism', 'select').options[0].textContent).toBe('Inherit (not set)')
    expect(control<HTMLInputElement>('SASL username', 'input').placeholder).not.toBe('$ConnectionString')
  })

  it('shows the Event Hubs profile defaults when this layer sets the profile', () => {
    const group: RuntimeEditorGroup = { ...KAFKA_GROUP, scriptConfig: { base_url: '', kafka: { topic: 'orders' } } }
    mount({ group, initial: runtimeDraftFromOverride({ kafka: { profile: 'eventhubs' }, override_fields: ['kafka.profile'] }) })
    clickTab('Kafka')
    expect(control<HTMLSelectElement>('Kafka security protocol', 'select').options[0].textContent).toBe('Inherit (SASL SSL)')
    expect(control<HTMLSelectElement>('SASL authentication mechanism', 'select').options[0].textContent).toBe('Inherit (PLAIN)')
  })

  it('drops an auto-pinned partner delimiter on erase even after a blur', () => {
    mount({ group: { name: 'LR Java', scriptId: 'jv', protocol: 'java_vuser', scriptConfig: { base_url: '', java_vuser: { param_left_brace: '{', param_right_brace: '}' } } } })
    clickTab('Java VUser')
    const left = () => control<HTMLInputElement>('Parameter left delimiter', 'input')
    typeInto(left(), '[')
    blur(left())
    setInput(left(), '')
    expect((lastRow()?.override_fields ?? []).filter(path => path.startsWith('java_vuser.param_'))).toEqual([])
    expect(lastRow()?.java_vuser?.param_right_brace).toBeUndefined()
  })

  it('drops an auto-pinned partner delimiter on erase after a tab switch remounts the field', () => {
    mount({ group: { name: 'LR Java', scriptId: 'jv', protocol: 'java_vuser', scriptConfig: { base_url: '', java_vuser: { param_left_brace: '{', param_right_brace: '}' } } } })
    clickTab('Java VUser')
    typeInto(control<HTMLInputElement>('Parameter left delimiter', 'input'), '[')
    clickTab('Think time')
    clickTab('Java VUser')
    setInput(control<HTMLInputElement>('Parameter left delimiter', 'input'), '')
    expect((lastRow()?.override_fields ?? []).filter(path => path.startsWith('java_vuser.param_'))).toEqual([])
  })

  it('warns while only one parameter delimiter is set and limits each to 8 characters', () => {
    mount({ group: { name: 'LR Java', scriptId: 'jv', protocol: 'java_vuser', scriptConfig: { base_url: '' } } })
    clickTab('Java VUser')
    const left = () => control<HTMLInputElement>('Parameter left delimiter', 'input')
    const right = () => control<HTMLInputElement>('Parameter right delimiter', 'input')
    const warnings = () => Array.from(container.querySelectorAll('[data-testid="java-vuser-delimiter-pair-warning"]'))
    expect(left().maxLength).toBe(8)
    expect(right().maxLength).toBe(8)
    expect(warnings()).toHaveLength(0)
    typeInto(left(), '<')
    blur(left())
    setInput(right(), '>')
    blur(right())
    expect(warnings()).toHaveLength(0)
    // Erasing the left one keeps the edited right one: the run refuses one delimiter alone.
    setInput(left(), '')
    expect(lastRow()?.java_vuser).toEqual({ param_right_brace: '>' })
    expect(warnings()).toHaveLength(1)
    expect(warnings()[0].getAttribute('role')).toBe('alert')
    expect(warnings()[0].textContent).toContain('Set both delimiters or reset both')
    // Retyping the erased side clears the warning.
    typeInto(left(), '<')
    expect(warnings()).toHaveLength(0)
    setInput(left(), '')
    expect(warnings()).toHaveLength(1)
    // So does resetting the pair.
    click(resetButton('java_vuser.param_right_brace')!)
    expect(warnings()).toHaveLength(0)
  })

  it('drops a partner pinned at the default beside a pair a lower layer cleared', () => {
    mount({
      group: { name: 'LR Java', scriptId: 'jv', protocol: 'java_vuser', scriptConfig: { base_url: '', java_vuser: { param_left_brace: '<<', param_right_brace: '>>' } } },
      scenarioDefault: { java_vuser: { param_left_brace: '', param_right_brace: '' }, override_fields: ['java_vuser.param_left_brace', 'java_vuser.param_right_brace'] } as RuntimeSettingsOverride,
    })
    clickTab('Java VUser')
    const left = () => control<HTMLInputElement>('Parameter left delimiter', 'input')
    typeInto(left(), '<')
    blur(left())
    setInput(left(), '')
    expect((lastRow()?.override_fields ?? []).filter(path => path.startsWith('java_vuser.param_'))).toEqual([])
  })

  it('reads the Event Hubs profile case-insensitively, as the validator and engine do', () => {
    const group: RuntimeEditorGroup = { ...KAFKA_GROUP, scriptConfig: { base_url: '', kafka: { profile: ' EventHubs', topic: 'orders' } } }
    mount({ group })
    clickTab('Kafka')
    expect(control<HTMLSelectElement>('Kafka security protocol', 'select').options[0].textContent).toBe('Inherit (SASL SSL)')
    expect(control<HTMLSelectElement>('SASL authentication mechanism', 'select').options[0].textContent).toBe('Inherit (PLAIN)')
    expect(control<HTMLInputElement>('SASL username', 'input').placeholder).toBe('Inherit ($ConnectionString)')
  })

  it('labels the explicit no-value choice with the Event Hubs profile default it runs with', () => {
    const group: RuntimeEditorGroup = { ...KAFKA_GROUP, scriptConfig: { base_url: '', kafka: { profile: 'eventhubs', topic: 'orders' } } }
    mount({ group, initial: runtimeDraftFromOverride({ kafka: { security_protocol: '' }, override_fields: ['kafka.security_protocol'] }) })
    clickTab('Kafka')
    const mechanism = control<HTMLSelectElement>('SASL authentication mechanism', 'select')
    const labels = Array.from(mechanism.options).map(option => option.textContent)
    expect(labels).not.toContain('None')
    expect(labels).toContain('No value (profile default: PLAIN)')
    setSelect(mechanism, optionByText(mechanism, 'No value (profile default: PLAIN)').value)
    expect(lastRow()?.override_fields ?? []).toContain('kafka.sasl_mechanism')
    const protocol = control<HTMLSelectElement>('Kafka security protocol', 'select')
    expect(protocol.options[protocol.selectedIndex].textContent).toBe('No value (profile default: SASL SSL)')
  })
})

describe('RuntimeSettingsGroupEditor settings for another protocol', () => {
  const HTTP_GROUP: RuntimeEditorGroup = { name: 'Checkout', scriptId: 'h1', protocol: 'http', scriptConfig: { base_url: 'https://example.test' } }

  it('lists sections left from another protocol and removes them, keeping the rest', () => {
    // The group's script changed from SOAP/Kafka to HTTP; the row still holds those sections.
    const initial = runtimeDraftFromOverride({
      soap: { version: '1.2' },
      kafka: { topic: 'orders' },
      pacing: { type: 'fixed_delay', delay_ms: 500 },
      override_fields: ['soap.version', 'kafka.topic', 'pacing.type', 'pacing.delay_ms'],
    })
    mount({ group: HTTP_GROUP, initial })
    const notice = container.querySelector('[data-testid="runtime-stale-sections-notice"]')
    expect(notice?.textContent).toContain('SOAP')
    expect(notice?.textContent).toContain('Kafka')
    expect(notice?.textContent).not.toContain('Iteration')

    act(() => {
      (container.querySelector('[data-testid="runtime-stale-sections-remove"]') as HTMLButtonElement).click()
    })
    const row = lastRow()
    expect(row?.soap).toBeUndefined()
    expect(row?.kafka).toBeUndefined()
    expect((row?.override_fields ?? []).filter(path => path.startsWith('soap') || path.startsWith('kafka'))).toEqual([])
    expect(row?.override_fields).toEqual(expect.arrayContaining(['pacing.type', 'pacing.delay_ms']))
    expect(row?.pacing?.delay_ms).toBe(500)
    expect(container.querySelector('[data-testid="runtime-stale-sections-notice"]')).toBeNull()
  })

  it('words the notice for sections a run still compiles but the script never reads', () => {
    const initial = runtimeDraftFromOverride({ http: { page_timeout_ms: 9000 }, override_fields: ['http.page_timeout_ms'] })
    mount({ group: KAFKA_GROUP, initial })
    const notice = container.querySelector('[data-testid="runtime-stale-sections-notice"]')
    expect(notice?.textContent).toContain('HTTP transport')
    expect(notice?.textContent).toContain('no effect')
    expect(notice?.textContent).not.toContain('leave them out')
  })

  it('lists override paths this version does not recognize and removes each one', () => {
    // A row a newer build wrote: one path this version cannot parse.
    const initial = runtimeDraftFromOverride({
      http: { request_timeout_ms: 5000 },
      pacing: { type: 'fixed_delay', delay_ms: 500 },
      override_fields: ['http.request_timeout_ms', 'http.future_field', 'pacing.type', 'pacing.delay_ms'],
    })
    mount({ group: HTTP_GROUP, initial })
    const notice = container.querySelector('[data-testid="runtime-unrecognized-paths-notice"]')
    expect(notice?.textContent).toContain('http.future_field')
    act(() => {
      (container.querySelector('[data-testid="runtime-unrecognized-path-remove"]') as HTMLButtonElement).click()
    })
    const row = lastRow()
    expect(row?.override_fields).not.toContain('http.future_field')
    expect(row?.override_fields).toEqual(expect.arrayContaining(['http.request_timeout_ms', 'pacing.type', 'pacing.delay_ms']))
    expect(row?.http?.request_timeout_ms).toBe(5000)
    expect(container.querySelector('[data-testid="runtime-unrecognized-paths-notice"]')).toBeNull()
  })

  it('shows no notice when every overridden section applies', () => {
    mount({ group: KAFKA_GROUP, initial: runtimeDraftFromOverride({ kafka: { topic: 'orders' }, override_fields: ['kafka.topic'] }) })
    expect(container.querySelector('[data-testid="runtime-stale-sections-notice"]')).toBeNull()
  })

  it('resets one section that no longer applies and keeps the others listed', () => {
    const initial = runtimeDraftFromOverride({
      soap: { version: '1.2' },
      kafka: { topic: 'orders' },
      override_fields: ['soap.version', 'kafka.topic'],
    })
    mount({ group: HTTP_GROUP, initial })
    act(() => {
      (container.querySelector('[data-testid="runtime-stale-reset-soap"]') as HTMLButtonElement).click()
    })
    expect(lastRow()?.soap).toBeUndefined()
    expect(lastRow()?.override_fields).toEqual(['kafka.topic'])
    const notice = container.querySelector('[data-testid="runtime-stale-sections-notice"]')
    expect(notice?.textContent).toContain('Kafka')
    expect(notice?.textContent).not.toContain('SOAP')
  })

  it('offers a browser group no HTTP transport panel and edits the shared settings it honors on its Browser sub-section', () => {
    const browserGroup: RuntimeEditorGroup = { name: 'Experience', scriptId: 'b1', protocol: 'browser', scriptConfig: { base_url: 'https://shop.example.test', browser: { engine: 'chromium' } } }
    mount({ group: browserGroup })
    for (const groupId of CANONICAL_RUNTIME_GROUP_IDS) {
      const pill = container.querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${groupId}"]`)
      expect(pill, groupId).not.toBeNull()
      act(() => pill!.click())
      expect(container.querySelector('[data-override-panel="http"]'), groupId).toBeNull()
      expect(container.querySelector('[data-http-subtab-panel]:not([data-http-subtab-panel="browser_emulation"])'), groupId).toBeNull()
      // The Target & identity hint does not send a browser group to HTTP Transport.
      expect(container.textContent ?? '', groupId).not.toContain('HTTP Transport → Request Defaults')
    }
    act(() => container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-protocol_behavior_session"]')!.click())
    const browserPanel = container.querySelector('[data-override-panel="browser"]')
    expect(browserPanel).not.toBeNull()
    const errorsSelect = browserPanel!.querySelector<HTMLSelectElement>(`select[aria-label="${runtimeConfigField('config.http.http_errors_as_warnings')!.label}"]`)
    expect(errorsSelect).not.toBeNull()
    act(() => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')?.set
      setter?.call(errorsSelect!, 'true')
      errorsSelect!.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(lastRow()?.override_fields).toEqual(['http.http_errors_as_warnings'])
    expect(lastRow()?.http).toEqual({ http_errors_as_warnings: true })
    expect(browserPanel!.querySelector(`select[aria-label="${runtimeConfigField('config.browser_emulation.cache.new_user_each_iteration')!.label}"]`)).not.toBeNull()
  })

  it('lists HTTP settings a browser group does not read, each with its own reset, and keeps the one it honors', () => {
    const browserGroup: RuntimeEditorGroup = { name: 'Experience', scriptId: 'b1', protocol: 'browser', scriptConfig: { base_url: 'https://shop.example.test', browser: { engine: 'chromium' } } }
    const initial = runtimeDraftFromOverride({
      http: { http_errors_as_warnings: true, request_timeout_ms: 45000, proxy_mode: 'custom' },
      browser_emulation: { mode: 'specific', cache: { new_user_each_iteration: true } },
      override_fields: ['http.http_errors_as_warnings', 'http.request_timeout_ms', 'http.proxy_mode', 'browser_emulation.mode', 'browser_emulation.cache.new_user_each_iteration'],
    })
    mount({ group: browserGroup, initial })
    const notice = container.querySelector('[data-testid="runtime-stale-sections-notice"]')
    expect(notice).not.toBeNull()
    const listed = Array.from(notice!.querySelectorAll('[data-stale-path]')).map(item => item.getAttribute('data-stale-path'))
    expect(listed.sort()).toEqual(['browser_emulation.mode', 'http.proxy_mode', 'http.request_timeout_ms'])
    act(() => {
      (container.querySelector('[data-testid="runtime-stale-reset-http.request_timeout_ms"]') as HTMLButtonElement).click()
    })
    expect(lastRow()?.override_fields).toEqual(expect.arrayContaining(['http.http_errors_as_warnings', 'http.proxy_mode', 'browser_emulation.cache.new_user_each_iteration']))
    expect(lastRow()?.override_fields).not.toContain('http.request_timeout_ms')
    expect(lastRow()?.http?.request_timeout_ms).toBeUndefined()
    act(() => {
      (container.querySelector('[data-testid="runtime-stale-sections-remove"]') as HTMLButtonElement).click()
    })
    expect(lastRow()?.override_fields?.slice().sort()).toEqual(['browser_emulation.cache.new_user_each_iteration', 'http.http_errors_as_warnings'])
    expect(lastRow()?.http).toEqual({ http_errors_as_warnings: true })
    expect(container.querySelector('[data-testid="runtime-stale-sections-notice"]')).toBeNull()
  })

  it('shows no notice while the group protocol is unknown', () => {
    mount({ group: { ...HTTP_GROUP, protocol: '' }, initial: runtimeDraftFromOverride({ soap: { version: '1.2' }, override_fields: ['soap.version'] }) })
    expect(container.querySelector('[data-testid="runtime-stale-sections-notice"]')).toBeNull()
  })
})

describe('protocol override tabs: explicit empty, zero and stored-value display', () => {
  const KAFKA_SASL_GROUP: RuntimeEditorGroup = {
    ...KAFKA_GROUP,
    scriptConfig: { base_url: '', kafka: { ...KAFKA_GROUP.scriptConfig!.kafka, sasl_username: 'script-user', schema_registry_url: 'https://registry.example.test' } },
  }

  it('clears an inherited identity or URL with "Override with no value", listing the path with no value', () => {
    mount({ group: KAFKA_SASL_GROUP })
    clickTab('Kafka')
    const username = fieldFor('kafka.sasl_username')
    const clear = Array.from(username.querySelectorAll('button')).find(b => b.textContent === 'Override with no value')
    expect(clear).toBeTruthy()
    click(clear!)
    expect(latest?.override_fields).toEqual(['kafka.sasl_username'])
    expect(control<HTMLInputElement>('SASL username', 'input').placeholder).toBe('Cleared')
  })

  it('clears an inherited broker URL with "Override with no value"', () => {
    mount({ group: { ...JMS_GROUP, scriptConfig: { base_url: '', jms: { ...JMS_GROUP.scriptConfig!.jms, broker_url: 'tcp://broker:55555' } } } })
    clickTab('JMS')
    click(Array.from(fieldFor('jms.broker_url').querySelectorAll('button')).find(b => b.textContent === 'Override with no value')!)
    expect(latest?.override_fields).toEqual(['jms.broker_url'])
    expect(effectiveRuntimeValue('jms.broker_url', { group: latest, script: { base_url: '', jms: { broker_url: 'tcp://broker:55555' } } }).value).toBe('')
  })

  it('clears an inherited secret name with "Override with no value"', () => {
    mount({ group: { name: 'Orders DB', scriptId: 'd1', protocol: 'database', scriptConfig: { base_url: '', database: { driver: 'postgres', dsn_secret: 'ORDERS_DSN' } } } })
    clickTab('Database')
    click(Array.from(fieldFor('database.dsn_secret').querySelectorAll('button')).find(b => b.textContent === 'Override with no value')!)
    expect(latest?.override_fields).toEqual(['database.dsn_secret'])
    expect(control<HTMLInputElement>('DSN project secret name', 'input').placeholder).toBe('Cleared')
  })

  it('reads a listed number with no stored value as 0, and sends whole numbers only', () => {
    const group: RuntimeEditorGroup = { ...GRPC_GROUP, scriptConfig: { base_url: '', grpc: { timeout_ms: 9000 } } }
    mount({ group, initial: runtimeDraftFromOverride({ override_fields: ['grpc.timeout_ms'] }) })
    clickTab('gRPC')
    const timeout = control<HTMLInputElement>('Default RPC timeout (ms)', 'input')
    expect(timeout.value).toBe('0')
    expect(timeout.step).toBe('1')
    setInput(timeout, '1.5')
    expect(latest?.grpc?.timeout_ms).toBe(1)
    expect(control<HTMLInputElement>('Maximum receive message size (bytes)', 'input').max).toBe('8388608')
  })

  it('bounds the Event Hubs tail poll interval and flags an out-of-range override', () => {
    const group: RuntimeEditorGroup = { name: 'Hub', scriptId: 'e1', protocol: 'eventhubs', scriptConfig: { base_url: '', eventhubs: { consumer_mode: 'processor' } } }
    mount({ group, initial: runtimeDraftFromOverride({ eventhubs: { tail_poll_interval_ms: 500 }, override_fields: ['eventhubs.tail_poll_interval_ms'] }) })
    clickTab('Event Hubs')
    const poll = control<HTMLInputElement>('Partition tail poll interval (ms)', 'input')
    expect([poll.min, poll.max]).toEqual(['10000', '300000'])
    expect(poll.getAttribute('aria-invalid')).toBe('true')
    expect(fieldFor('eventhubs.tail_poll_interval_ms').querySelector('[role="alert"]')?.textContent).toContain('10000 to 300000')
  })

  it('clears an inherited list with "Override with no entries"', () => {
    const group: RuntimeEditorGroup = { ...GRPC_GROUP, scriptConfig: { base_url: '', grpc: { proto_files: ['orders.proto'] } } }
    mount({ group })
    clickTab('gRPC')
    click(Array.from(fieldFor('grpc.proto_files').querySelectorAll('button')).find(b => b.textContent === 'Override with no entries')!)
    expect(latest?.override_fields).toEqual(['grpc.proto_files'])
    expect(effectiveRuntimeValue('grpc.proto_files', { group: latest, script: group.scriptConfig }).value).toEqual([])
    expect(control<HTMLTextAreaElement>('Protobuf descriptor files', 'textarea').placeholder).toBe('No entries (overrides inherited)')
  })

  it('shows a stored empty list loaded with the editor as cleared, not as the inherited entries', () => {
    const group: RuntimeEditorGroup = { ...GRPC_GROUP, scriptConfig: { base_url: '', grpc: { proto_files: ['orders.proto'] } } }
    mount({ group, initial: runtimeDraftFromOverride({ override_fields: ['grpc.proto_files'] }) })
    clickTab('gRPC')
    const textarea = control<HTMLTextAreaElement>('Protobuf descriptor files', 'textarea')
    expect(textarea.value).toBe('')
    expect(textarea.placeholder).toBe('No entries (overrides inherited)')
  })

  it('selects the canonical option for a stored value in another letter case, leaving the row as stored', () => {
    const initial = runtimeDraftFromOverride({ kafka: { security_protocol: 'SASL_SSL' }, override_fields: ['kafka.security_protocol'] })
    mount({ group: KAFKA_GROUP, initial })
    clickTab('Kafka')
    const select = control<HTMLSelectElement>('Kafka security protocol', 'select')
    expect(select.value).toBe('sasl_ssl')
    expect(Array.from(select.options).some(option => (option.textContent || '').includes('not supported here'))).toBe(false)
    expect(latest).toBeUndefined()
  })
})

describe('RuntimeSettingsGroupEditor native protocol summary and rail', () => {
  const summaryRow = (section: string) => container.querySelector(`[data-testid="runtime-summary-row-${section}"]`)
  const railSearch = (query: string) => {
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
    setInput(search, query)
  }
  const visiblePills = () => Array.from(container.querySelectorAll('[data-canonical-group]')).map(pill => pill.getAttribute('data-canonical-group'))

  it('lists an applicable protocol section in the Summary with its effective values, a partial source and a Clear that resets the section', () => {
    const initial = runtimeDraftFromOverride({ kafka: { topic: 'payments', acks: 'leader' }, override_fields: ['kafka.topic', 'kafka.acks'] })
    mount({ group: KAFKA_GROUP, initial })
    expect(summaryRow('jms')).toBeNull()
    const row = summaryRow('kafka')!
    expect(row.textContent).toContain('Kafka')
    expect(row.textContent).toContain('Default Kafka topic: payments')
    expect(row.textContent).toContain('Producer acknowledgement level: Leader')
    expect(row.textContent).not.toContain('script-literal')
    expect(row.textContent).toContain('Partly overridden')
    click(Array.from(row.querySelectorAll('button')).find(b => b.textContent === 'Reset to inherited')!)
    expect(lastRow()?.kafka).toBeUndefined()
    expect(lastRow()?.override_fields ?? []).not.toContain('kafka.topic')
    expect(summaryRow('kafka')!.textContent).toContain('Default Kafka topic: orders')
    expect(summaryRow('kafka')!.textContent).toContain('Script value')
    expect(summaryRow('kafka')!.querySelector('button')).toBeNull()
  })

  it('reads a v1 row carrying a protocol section whole as a whole-section group override', () => {
    mount({ group: KAFKA_GROUP, initial: runtimeDraftFromOverride({ kafka: { topic: 'payments' } }) })
    expect(summaryRow('kafka')!.textContent).toContain('Default Kafka topic: payments')
    expect(summaryRow('kafka')!.textContent).toContain('Group override')
  })

  it('shows each protocol field with its catalog unit and catalog description as help', () => {
    mount({ group: KAFKA_GROUP })
    clickTab('target_identity')
    expect(container.querySelector('[data-field-help="kafka.topic"]')?.textContent).toBe(runtimeConfigField('kafka.topic')?.description)
    expect(control<HTMLInputElement>('Maximum record size (bytes)', 'input')).toBeTruthy()
    clickTab('protocol_behavior_session')
    const auth = Array.from(container.querySelectorAll('select')).find(select => Array.from(select.options).some(option => option.value === 'all'))!
    expect(Array.from(auth.options).map(option => option.textContent)).toContain('All in-sync replicas')
  })

  it('counts native protocol overrides on their rail pill', () => {
    const initial = runtimeDraftFromOverride({ kafka: { topic: 'payments', acks: 'leader' }, override_fields: ['kafka.topic', 'kafka.acks'] })
    mount({ group: KAFKA_GROUP, initial })
    const counts = Array.from(container.querySelectorAll('[data-testid^="runtime-settings-canonical-group-overrides-"]'))
      .reduce((total, badge) => total + Number.parseInt(badge.textContent || '0', 10), 0)
    expect(counts).toBe(2)
  })

  it('finds settings by their on-screen labels and native protocol fields', () => {
    mount({ group: KAFKA_GROUP })
    railSearch('sasl')
    expect(visiblePills()).toContain('security_proxy_auth')
    railSearch('Bootstrap')
    expect(visiblePills()).toContain('target_identity')
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: { name: 'API', scriptId: 'h1', protocol: 'http', scriptConfig: { base_url: '' } } })
    railSearch('Keep-alive')
    expect(visiblePills()).toContain('transport_connections')
    railSearch('max connections')
    expect(visiblePills()).toContain('transport_connections')
    railSearch('proxy password')
    expect(visiblePills()).toContain('security_proxy_auth')
  })

  it('names the base URL the way the Author view does for the script protocol', () => {
    mount({ group: { name: 'Feed', scriptId: 'w1', protocol: 'websocket', scriptConfig: { base_url: 'wss://feed.example.test' } } })
    clickTab('Target & identity')
    expect(control<HTMLInputElement>('WebSocket URL', 'input').placeholder).toContain('wss://feed.example.test')
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: GRPC_GROUP })
    clickTab('Target & identity')
    expect(control<HTMLInputElement>('gRPC target', 'input')).toBeTruthy()
  })

  it('focuses the control a search hit stands for when its pill opens the tab', () => {
    mount({ group: { name: 'API', scriptId: 'h1', protocol: 'http', scriptConfig: { base_url: '' } } })
    railSearch('Max retries')
    expect(visiblePills()).toContain('errors_logging_diagnostics')
    click(container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-errors_logging_diagnostics"]')!)
    const focused = document.activeElement as HTMLElement | null
    expect(focused?.closest('[data-override-path]')?.getAttribute('data-override-path')).toBe('error_handling.max_retries')
    expect(focused?.tagName).toBe('INPUT')

    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: KAFKA_GROUP })
    railSearch('brokers')
    click(container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-target_identity"]')!)
    expect(shownRuntimePanels(container)).toContain('kafka')
    expect((document.activeElement as HTMLElement | null)?.closest('[data-override-path]')?.getAttribute('data-override-path')).toBe('kafka.brokers')
  })
})

describe('Summary rows for the base URL and protocol sections', () => {
  const DATABASE_GROUP: RuntimeEditorGroup = { name: 'Reports', scriptId: 'db-script', protocol: 'database', scriptConfig: { base_url: '', database: { driver: 'postgres', max_rows: 100 } } as unknown as ScriptConfig }
  const summaryRow = (label: string) => Array.from(container.querySelectorAll('.runtime-override-summary tbody tr')).find(row => row.querySelector('td')?.textContent === label) as HTMLElement | undefined

  it('lists database overrides with their source and a Clear that keeps other overrides', () => {
    mount({
      group: DATABASE_GROUP,
      initial: runtimeDraftFromOverride({ database: { max_rows: 500, read_only: true }, pacing: { type: 'fixed_delay', delay_ms: 250 }, override_fields: ['database.max_rows', 'database.read_only', 'pacing'] }),
    })
    const row = summaryRow('Database')
    expect(row?.textContent).toContain('Maximum rows fetched per query: 500')
    expect(row?.textContent).toContain('Read-only session mode')
    expect(row?.textContent).toContain('Database driver: PostgreSQL')
    expect(row?.querySelector('.runtime-source-badge')?.className).toContain('source-mixed')
    click(row!.querySelector('button[aria-label="Reset to inherited (Database)"]')!)
    expect(latest?.override_fields).toEqual(['pacing'])
    expect(summaryRow('Database')?.querySelector('.runtime-source-badge')?.textContent).toBe('Script value')
  })

  it('shows a base URL and a SOAP override, hides the WS-Security password and clears each', () => {
    mount({
      group: { name: 'Orders', scriptId: 'soap-script', protocol: 'soap', scriptConfig: { base_url: 'https://script.example.test' } as ScriptConfig },
      initial: runtimeDraftFromOverride({
        base_url: 'https://group.example.test',
        soap: { version: '1.2', ws_security: { username_token: { username: 'svc', password: 'hunter2' } } },
        override_fields: ['base_url', 'soap.version', 'soap.ws_security.username_token.username', 'soap.ws_security.username_token.password'],
      }),
    })
    expect(summaryRow('Base URL')?.textContent).toContain('https://group.example.test')
    const soap = summaryRow('SOAP')
    expect(soap?.textContent).toContain('SOAP 1.2')
    expect(soap?.textContent).toContain('svc')
    expect(soap?.textContent).not.toContain('hunter2')
    click(summaryRow('Base URL')!.querySelector('button[aria-label="Reset to inherited (Base URL)"]')!)
    expect(latest?.override_fields).not.toContain('base_url')
    expect(summaryRow('Base URL')?.textContent).toContain('https://script.example.test')
    click(summaryRow('SOAP')!.querySelector('button[aria-label="Reset to inherited (SOAP)"]')!)
    expect(latest).toBeUndefined()
  })

  it('counts and searches native protocol overrides in the rail', () => {
    mount({ group: DATABASE_GROUP, initial: runtimeDraftFromOverride({ database: { max_rows: 500, read_only: true }, override_fields: ['database.max_rows', 'database.read_only'] }) })
    // database.max_rows and read_only are Protocol behavior & session fields in the catalog.
    const behavior = container.querySelector('[data-testid="runtime-settings-canonical-group-overrides-protocol_behavior_session"]') as HTMLElement
    expect(behavior?.textContent).toContain('2')
    const search = container.querySelector('[data-testid="runtime-settings-canonical-group-search"]') as HTMLInputElement
    setInput(search, 'Maximum rows')
    expect(container.querySelector('[data-testid="runtime-settings-canonical-group-protocol_behavior_session"]')).not.toBeNull()
    expect(container.textContent).not.toContain('No settings match this search')
  })

  it('names every WebSocket leaf the group overrides', () => {
    mount({
      group: { name: 'Feed', scriptId: 'ws-script', protocol: 'websocket', scriptConfig: { base_url: '' } as ScriptConfig },
      initial: runtimeDraftFromOverride({ websocket: { read_timeout_ms: 45000, origin: 'https://app.example.test' }, override_fields: ['websocket.read_timeout_ms', 'websocket.origin'] }),
    })
    const row = summaryRow('WebSocket')
    expect(row?.textContent).toContain('Read timeout 45000 ms (45 s)')
    expect(row?.textContent).toContain('Origin https://app.example.test')
  })

  it('resets every override in the layer after confirmation', () => {
    mount({ group: DATABASE_GROUP, initial: runtimeDraftFromOverride({ base_url: 'https://group.example.test', database: { max_rows: 500 }, override_fields: ['base_url', 'database.max_rows'] }) })
    click(container.querySelector('[data-testid="runtime-reset-all"]')!)
    expect(container.querySelector('[data-testid="runtime-reset-all-confirm"]')?.textContent).toContain('Reset 2 overrides')
    // Nothing changes until the reset is confirmed.
    expect(latest).toBeUndefined()
    latest = { override_fields: ['sentinel'] } as unknown as ScenarioRuntimeSettingsDraft
    click(container.querySelector('[data-testid="runtime-reset-all-confirm-button"]')!)
    expect(latest).toBeUndefined()
    expect(container.querySelector('[data-testid="runtime-reset-all"]')).toBeNull()
    expect(summaryRow('Base URL')?.querySelector('.runtime-source-badge')?.className).not.toContain('source-group')
  })
})

describe('RuntimeSettingsGroupEditor settings a group does not read', () => {
  const BROWSER_GROUP: RuntimeEditorGroup = { name: 'Experience', scriptId: 'b1', protocol: 'browser', scriptConfig: { base_url: 'https://shop.example.test', browser: { engine: 'chromium' } } }
  const staleListed = () => Array.from(container.querySelectorAll('[data-testid="runtime-stale-sections-notice"] [data-stale-path]'))
    .map(item => item.getAttribute('data-stale-path'))
    .sort()

  it('lists each HTTP setting of a whole v1 http section a browser group does not read, and resets one without listing the rest', () => {
    // A stored v1 row: no override_fields, so the http section applies whole.
    const initial = runtimeDraftFromOverride({ http: { http_errors_as_warnings: true, request_timeout_ms: 45000, proxy_mode: 'custom' } })
    mount({ group: BROWSER_GROUP, initial })
    expect(staleListed()).toEqual(['http.proxy_mode', 'http.request_timeout_ms'])
    act(() => {
      (container.querySelector('[data-testid="runtime-stale-reset-http.request_timeout_ms"]') as HTMLButtonElement).click()
    })
    expect(lastRow()?.http).toEqual({ http_errors_as_warnings: true, proxy_mode: 'custom' })
    expect(lastRow()?.override_fields).toEqual(expect.arrayContaining(['http.http_errors_as_warnings', 'http.proxy_mode']))
    expect(lastRow()?.override_fields).not.toContain('http.request_timeout_ms')
    // The section's other HTTP leaves (no value, read by no group here) are not left to reset.
    expect(staleListed()).toEqual(['http.proxy_mode'])
    act(() => {
      (container.querySelector('[data-testid="runtime-stale-reset-http.proxy_mode"]') as HTMLButtonElement).click()
    })
    expect(lastRow()?.http).toEqual({ http_errors_as_warnings: true })
    expect(container.querySelector('[data-testid="runtime-stale-sections-notice"]')).toBeNull()
  })

  it('lists the browser emulation settings of a whole v1 section a browser group does not read and keeps its new-user cache rows', () => {
    const initial = runtimeDraftFromOverride({ browser_emulation: { mode: 'specific', browser_type: 'chrome', cache: { simulate_cache: true, new_user_each_iteration: true } } })
    mount({ group: BROWSER_GROUP, initial })
    expect(staleListed()).toEqual(['browser_emulation.browser_type', 'browser_emulation.cache.simulate_cache', 'browser_emulation.mode'])
    act(() => {
      (container.querySelector('[data-testid="runtime-stale-sections-remove"]') as HTMLButtonElement).click()
    })
    expect(lastRow()?.browser_emulation?.mode).toBeUndefined()
    expect(lastRow()?.browser_emulation?.browser_type).toBeUndefined()
    expect(lastRow()?.browser_emulation?.cache?.simulate_cache).toBeUndefined()
    expect(lastRow()?.browser_emulation?.cache?.new_user_each_iteration).toBe(true)
    expect(container.querySelector('[data-testid="runtime-stale-sections-notice"]')).toBeNull()
  })

  it('keeps a whole v1 http section listed nowhere stale when an HTTP group shares the scope', () => {
    const initial = runtimeDraftFromOverride({ http: { request_timeout_ms: 45000, proxy_mode: 'custom' } })
    mount({ group: { name: 'Scenario defaults', scriptId: 'scenario' }, applicableProtocols: ['browser', 'http'], overrideLabel: 'Scenario default', initial })
    expect(container.querySelector('[data-testid="runtime-stale-sections-notice"]')).toBeNull()
  })
})

describe('RuntimeSettingsGroupEditor mode-specific protocol fields', () => {
  const railSearch = (query: string) => setInput(container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!, query)
  const searchFindsNothing = () => container.querySelector('[data-testid="runtime-settings-canonical-group-search-empty"]') !== null
  const shownPaths = () => {
    const paths = new Set<string>()
    for (const groupId of CANONICAL_RUNTIME_GROUP_IDS) {
      const pill = container.querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${groupId}"]`)
      expect(pill, groupId).not.toBeNull()
      act(() => pill!.click())
      for (const node of Array.from(container.querySelectorAll('.runtime-override-field[data-override-path]'))) paths.add(node.getAttribute('data-override-path')!)
    }
    return paths
  }

  it('offers Event Hubs processor and exclusive fields and the SMTP sender and recipients on a scope-wide mount', () => {
    mount({ group: { name: 'Scenario defaults', scriptId: 'scenario' }, applicableProtocols: ['eventhubs', 'network'], overrideLabel: 'Scenario default' })
    const paths = shownPaths()
    for (const path of ['eventhubs.checkpoint_container_url', 'eventhubs.processor_max_partitions', 'eventhubs.owner_level', 'eventhubs.tail_poll_interval_ms', 'network.from', 'network.to']) {
      expect(paths.has(path), path).toBe(true)
    }
  })

  it('searches only the mode-specific fields a group renders', () => {
    const observer: RuntimeEditorGroup = { name: 'Hub', scriptId: 'e1', protocol: 'eventhubs', scriptConfig: { base_url: '', eventhubs: { consumer_mode: 'observer' } } }
    mount({ group: observer })
    railSearch('Exclusive consumer owner level')
    expect(searchFindsNothing()).toBe(true)
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: { ...observer, scriptConfig: { base_url: '', eventhubs: { consumer_mode: 'exclusive' } } } })
    railSearch('Exclusive consumer owner level')
    expect(searchFindsNothing()).toBe(false)
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: { name: 'Mail', scriptId: 'n1', protocol: 'network', scriptConfig: { base_url: '', network: { subprotocol: 'tcp' } } } })
    railSearch('SMTP sender address')
    expect(searchFindsNothing()).toBe(true)
  })
})
