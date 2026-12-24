// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { ScriptRuntimeSettingsView } from './ScriptRuntimeSettingsView'
import type { HTTPTransportTabId, RuntimeSettingsSectionId } from './scriptEditorRuntimeSettingsModel'
import AppiumRuntimeFields from './AppiumRuntimeFields'
import { RUNTIME_CONFIG_FIELDS, runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import { CANONICAL_RUNTIME_GROUP_IDS } from './runtime-settings/canonicalRuntimeTaxonomy'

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
})

function script(protocol: string, config: Partial<ScriptDefinition['config']>): ScriptDefinition {
  return { name: `${protocol} script`, version: '1', protocol, actions: [], config: { base_url: '', ...config } as ScriptDefinition['config'] }
}

/** The Author view with its own section and tab state, as the Script Editor mounts it. */
function AuthorHarness({ value, initialSection, initialTab, onUpdateField }: { value: ScriptDefinition; initialSection: RuntimeSettingsSectionId; initialTab: HTTPTransportTabId; onUpdateField: (path: string, value: unknown) => void }) {
  const [section, setSection] = useState(initialSection)
  const [tab, setTab] = useState(initialTab)
  return (
    <ScriptRuntimeSettingsView
      activeHTTPTransportTab={tab}
      activeSection={section}
      onSelectHTTPTransportTab={setTab}
      onSelectSection={setSection}
      onUpdateField={onUpdateField}
      script={value}
    />
  )
}

function render(value: ScriptDefinition, activeSection: RuntimeSettingsSectionId, activeHTTPTransportTab: HTTPTransportTabId = 'timeouts', onUpdateField = vi.fn()) {
  act(() => root.render(<AuthorHarness key={`${value.protocol}:${activeSection}`} value={value} initialSection={activeSection} initialTab={activeHTTPTransportTab} onUpdateField={onUpdateField} />))
  return onUpdateField
}

/** Opens a canonical group from the rail, as a user moves between groups. */
function openGroup(groupId: string) {
  const pill = container.querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${groupId}"]`)
  expect(pill, groupId).not.toBeNull()
  act(() => pill!.click())
}

function findField<T extends HTMLElement>(path: string, selector: string): T | null {
  return container.querySelector<T>(`[data-catalog-path="${path}"] ${selector}`) ?? container.querySelector<T>(`${selector}[data-catalog-path="${path}"]`)
}

/** The control for a catalog path, opening the canonical group that holds it when it is not on screen. */
function field<T extends HTMLElement = HTMLInputElement>(path: string, selector = 'input'): T {
  let node = findField<T>(path, selector)
  const group = runtimeConfigField(path)?.group
  if (!node && group) {
    openGroup(group)
    node = findField<T>(path, selector)
  }
  expect(node, path).not.toBeNull()
  return node!
}

function type(input: HTMLInputElement | HTMLTextAreaElement, value: string) {
  act(() => {
    const prototype = input instanceof HTMLTextAreaElement ? window.HTMLTextAreaElement.prototype : window.HTMLInputElement.prototype
    Object.getOwnPropertyDescriptor(prototype, 'value')?.set?.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

function choose(select: HTMLSelectElement, value: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')?.set?.call(select, value)
    select.dispatchEvent(new Event('change', { bubbles: true }))
  })
}

function click(element: HTMLElement) {
  act(() => element.click())
}

/** A button by its text, looking through the canonical groups when it is not on screen. */
function button(text: string): HTMLButtonElement {
  const find = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(candidate => candidate.textContent?.trim() === text)
  let found = find()
  for (const group of CANONICAL_RUNTIME_GROUP_IDS) {
    if (found) break
    openGroup(group)
    found = find()
  }
  expect(found, text).toBeTruthy()
  return found!
}

describe('Kafka runtime section', () => {
  it('appears only for Kafka scripts and drops the Base URL field', () => {
    render(script('kafka', {}), 'kafka')
    expect(container.querySelector('[data-runtime-section="kafka"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="kafka-runtime-section"]')).not.toBeNull()
    expect(container.querySelector('[data-author-field="base_url"]')).toBeNull()

    render(script('http', {}), 'kafka')
    expect(container.querySelector('[data-runtime-section="kafka"]')).toBeNull()
    expect(container.querySelector('[data-testid="kafka-runtime-section"]')).toBeNull()
  })

  it('edits brokers and producer batching without dropping the rest of config.kafka', () => {
    const onUpdateField = render(script('kafka', { kafka: { topic: 'orders', mock: true } }), 'kafka')
    type(field<HTMLTextAreaElement>('config.kafka.brokers', 'textarea'), 'b1:9092\nb2:9092')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.kafka', { topic: 'orders', mock: true, brokers: ['b1:9092', 'b2:9092'] })
    type(field('config.kafka.producer.retries'), '0')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.kafka', { topic: 'orders', mock: true, producer: { retries: 0 } })
  })

  it('turns OAuth on with the only accepted mode and removes the whole block when turned off', () => {
    const onUpdateField = render(script('kafka', { kafka: { sasl_mechanism: 'oauthbearer' } }), 'kafka')
    expect(container.querySelector('[data-testid="kafka-oauth-fields"]')).toBeNull()
    click(field('config.kafka.oauth.mode'))
    expect(onUpdateField).toHaveBeenLastCalledWith('config.kafka', { sasl_mechanism: 'oauthbearer', oauth: { mode: 'client_credentials' } })

    render(script('kafka', { kafka: { sasl_mechanism: 'oauthbearer', oauth: { mode: 'client_credentials', client_id: 'svc' } } }), 'kafka', 'timeouts', onUpdateField)
    expect(container.querySelector('[data-testid="kafka-oauth-fields"]')).not.toBeNull()
    click(field('config.kafka.oauth.mode'))
    expect(onUpdateField).toHaveBeenLastCalledWith('config.kafka', { sasl_mechanism: 'oauthbearer' })
  })

  it('keeps a script-sourced SASL password readable and labels a secret reference', () => {
    render(script('kafka', { kafka: { sasl_password: 'imported-literal', oauth: { mode: 'client_credentials', client_secret_ref: 'KAFKA_OAUTH' } as never } }), 'kafka')
    const password = field('config.kafka.sasl_password')
    expect(password.type).toBe('text')
    expect(password.value).toBe('imported-literal')
    expect(container.querySelector('[data-catalog-path="config.kafka.sasl_password"] [data-secret-reference-note]')).toBeNull()
    expect(container.querySelector('[data-catalog-path="config.kafka.oauth.client_secret_ref"] [data-secret-reference-note]')?.textContent).toContain('KAFKA_OAUTH')

    render(script('kafka', { kafka: { sasl_password: '{{secret.KAFKA_PASSWORD}}' } }), 'kafka')
    expect(field('config.kafka.sasl_password').value).toBe('{{secret.KAFKA_PASSWORD}}')
    expect(container.querySelector('[data-catalog-path="config.kafka.sasl_password"] [data-secret-reference-note]')?.textContent).toContain('KAFKA_PASSWORD')
  })

  it('shows backend defaults for unset selects and removes preserved non-executable properties', () => {
    const onUpdateField = render(script('kafka', { kafka: { topic: 'orders', properties: { 'linger.ms': '5' } } }), 'kafka')
    expect(field<HTMLSelectElement>('config.kafka.acks', 'select').value).toBe('all')
    expect(field<HTMLSelectElement>('config.kafka.compression', 'select').value).toBe('none')
    expect(field<HTMLSelectElement>('config.kafka.auto_offset_reset', 'select').value).toBe('latest')
    click(button('Remove preserved properties'))
    expect(onUpdateField).toHaveBeenLastCalledWith('config.kafka', { topic: 'orders' })
  })

  it('shows the engine fallbacks for an unset timeout and mock partition count', () => {
    render(script('kafka', { kafka: { topic: 'orders' } }), 'kafka')
    expect(field('config.kafka.timeout_ms').value).toBe('5000')
    expect(field('config.kafka.partitions').placeholder).toBe('4')
  })

  it('shows the Event Hubs profile security defaults when the profile is eventhubs and security is unset', () => {
    render(script('kafka', { kafka: { profile: 'eventhubs' } }), 'kafka')
    expect(field<HTMLSelectElement>('config.kafka.security_protocol', 'select').value).toBe('sasl_ssl')
    expect(field<HTMLSelectElement>('config.kafka.sasl_mechanism', 'select').value).toBe('plain')
    render(script('kafka', { kafka: { profile: 'eventhubs', security_protocol: 'ssl', sasl_mechanism: 'oauthbearer' } }), 'kafka')
    expect(field<HTMLSelectElement>('config.kafka.security_protocol', 'select').value).toBe('ssl')
    expect(field<HTMLSelectElement>('config.kafka.sasl_mechanism', 'select').value).toBe('oauthbearer')
    render(script('kafka', { kafka: { profile: 'EventHubs' } }), 'kafka')
    expect(field<HTMLSelectElement>('config.kafka.security_protocol', 'select').value).toBe('sasl_ssl')
    expect(field<HTMLSelectElement>('config.kafka.sasl_mechanism', 'select').value).toBe('plain')
    render(script('kafka', {}), 'kafka')
    expect(field<HTMLSelectElement>('config.kafka.security_protocol', 'select').value).toBe('plaintext')
    expect(field<HTMLSelectElement>('config.kafka.sasl_mechanism', 'select').value).toBe('')
  })
})

describe('Database runtime fields', () => {
  it('offers only sqlite and postgres, shows an unset driver as unset and a stored unsupported one as stored', () => {
    render(script('database', { database: {} }), 'script_config')
    const driver = field<HTMLSelectElement>('config.database.driver', 'select')
    expect(driver.value).toBe('')
    expect(Array.from(driver.options).map(option => option.value)).toEqual(['', 'sqlite', 'postgres'])

    render(script('database', { database: { driver: 'mysql' } }), 'script_config')
    const stored = field<HTMLSelectElement>('config.database.driver', 'select')
    expect(stored.value).toBe('mysql')
    expect(Array.from(stored.options).map(option => option.value)).toEqual(['sqlite', 'postgres', 'mysql'])
  })

  it('shows a stored sqlite3 driver as SQLite, not as unsupported', () => {
    render(script('database', { database: { driver: 'sqlite3', dsn: ':memory:' } }), 'script_config')
    const driver = field<HTMLSelectElement>('config.database.driver', 'select')
    expect(driver.value).toBe('sqlite3')
    expect(driver.selectedOptions[0]?.textContent).toBe('SQLite (in-memory)')
    expect(Array.from(driver.options).some(option => option.textContent?.includes('not supported'))).toBe(false)
  })

  it('switches the DSN placeholder to the selected driver and keeps the DSN readable', () => {
    // The DSN is a security setting of the Database section; the driver is the script's target.
    render(script('database', { database: { driver: 'postgres', dsn: 'postgres://app:pw@db.example.test/orders' } }), 'database')
    const dsn = field('config.database.dsn')
    expect(dsn.closest('[data-canonical-group]')?.getAttribute('data-canonical-group')).toBe('security_proxy_auth')
    expect(dsn.type).toBe('text')
    expect(dsn.value).toBe('postgres://app:pw@db.example.test/orders')
    expect(dsn.placeholder).toMatch(/^postgres:\/\//)
    render(script('database', { database: { driver: 'sqlite', dsn: ':memory:' } }), 'database')
    expect(field('config.database.dsn').placeholder).not.toMatch(/^postgres:\/\//)
    const onUpdateField = render(script('database', { database: { driver: 'postgres', dsn: 'postgres://app:pw@db.example.test/orders' } }), 'script_config')
    expect(container.querySelector('[data-catalog-path="config.database.dsn"]')).toBeNull()
    choose(field<HTMLSelectElement>('config.database.driver', 'select'), 'sqlite')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.database.driver', 'sqlite')
  })

  it('describes the DSN the run uses when the script holds both a DSN and a secret name', () => {
    const summary = () => Array.from(container.querySelectorAll('.section-toggle'))
      .find(toggle => toggle.querySelector('.section-label')?.textContent === 'Database runtime')?.querySelector('.section-summary')?.textContent
    render(script('database', { database: { driver: 'postgres', dsn: 'postgres://app@db.example.test/orders', dsn_secret: 'ORDERS_DSN' } }), 'database')
    expect(summary()).toBe('DSN configured')
    openGroup('security_proxy_auth')
    expect(container.querySelector('[data-catalog-path="config.database.dsn_secret"] [data-secret-reference-note]')?.textContent)
      .toBe('The DSN / fixture below is used at run time; clear it to use project secret ORDERS_DSN.')
    render(script('database', { database: { driver: 'postgres', dsn_secret: 'ORDERS_DSN' } }), 'database')
    expect(summary()).toBe('Secret-backed DSN')
  })

  it('shows unset read-only and rollback guards as off, as the engine runs them', () => {
    const onUpdateField = render(script('database', { database: { driver: 'sqlite' } }), 'database')
    openGroup('protocol_behavior_session')
    const checkbox = (text: string) => Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')).find(input => input.closest('label')?.textContent?.includes(text))!
    expect(checkbox('Read-only session mode').checked).toBe(false)
    expect(checkbox('Rollback uncommitted transactions on teardown').checked).toBe(false)
    expect(field('config.database.max_open_conns').value).toBe('')
    type(field('config.database.conn_max_lifetime_ms'), '60000')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.database', { driver: 'sqlite', conn_max_lifetime_ms: 60000 })
  })
})

describe('JMS, Event Hubs, gRPC and network fields', () => {
  it('edits JMS properties, keeps the password readable and shows unset mock as off', () => {
    const onUpdateField = render(script('jms-solace', { jms: { provider: 'solace', password: 'imported-pw', properties: { 'Solace_JMS_VPN': 'perf' } } }), 'jms')
    const password = field('config.jms.password')
    expect(password.type).toBe('text')
    expect(password.value).toBe('imported-pw')
    openGroup('protocol_behavior_session')
    const mock = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')).find(input => input.closest('label')?.textContent?.includes('Use in-memory mock JMS broker'))!
    expect(mock.checked).toBe(false)
    const group = container.querySelector('[data-catalog-path="config.jms.properties"]')!
    type(group.querySelector<HTMLInputElement>('[aria-label="New Connection properties key"]')!, 'jms_ClientAck')
    type(group.querySelector<HTMLInputElement>('[aria-label="New Connection properties value"]')!, 'true')
    click(button('Add property'))
    expect(onUpdateField).toHaveBeenLastCalledWith('config.jms', { provider: 'solace', password: 'imported-pw', properties: { Solace_JMS_VPN: 'perf', jms_ClientAck: 'true' } })
  })

  it('refuses a duplicate JMS property key instead of overwriting the entry', () => {
    const onUpdateField = render(script('jms-solace', { jms: { provider: 'solace', properties: { a: '1', b: '2' } } }), 'jms')
    openGroup('protocol_behavior_session')
    const group = container.querySelector('[data-catalog-path="config.jms.properties"]')!
    type(group.querySelector<HTMLInputElement>('[aria-label="Connection properties key 2"]')!, 'a')
    expect(onUpdateField).not.toHaveBeenCalled()
    type(group.querySelector<HTMLInputElement>('[aria-label="New Connection properties key"]')!, 'b')
    expect(button('Add property').disabled).toBe(true)
  })

  it('never commits an empty or whitespace-variant JMS property key on rename', () => {
    const onUpdateField = render(script('jms-solace', { jms: { provider: 'solace', properties: { foo: '1', bar: '2' } } }), 'jms')
    openGroup('protocol_behavior_session')
    const group = container.querySelector('[data-catalog-path="config.jms.properties"]')!
    const key2 = () => group.querySelector<HTMLInputElement>('[aria-label="Connection properties key 2"]')!
    type(key2(), '')
    expect(onUpdateField).not.toHaveBeenCalled()
    expect(key2().value).toBe('')
    expect(key2().getAttribute('aria-invalid')).toBe('true')
    expect(group.querySelector('[role="alert"]')?.textContent).toContain('Enter a key')
    type(key2(), '   ')
    expect(onUpdateField).not.toHaveBeenCalled()
    type(key2(), 'foo ')
    expect(onUpdateField).not.toHaveBeenCalled()
    expect(group.querySelector('[role="alert"]')?.textContent).toContain('foo is already defined')
    // A valid rename is stored trimmed.
    type(key2(), ' baz ')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.jms', { provider: 'solace', properties: { foo: '1', baz: '2' } })
  })

  it('refuses an empty or whitespace-variant gRPC metadata key on rename', () => {
    const onUpdateField = render(script('grpc', { grpc: { metadata: { authorization: 'x', tenant: 'a' } } }), 'grpc')
    openGroup('protocol_behavior_session')
    const group = container.querySelector('[data-catalog-path="config.grpc.metadata"]')!
    const key1 = () => group.querySelector<HTMLInputElement>('[aria-label="Default call metadata key 1"]')!
    type(key1(), '')
    type(key1(), 'tenant ')
    expect(onUpdateField).not.toHaveBeenCalled()
    // Leaving the field drops the draft and shows the stored key again.
    act(() => { key1().dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    expect(key1().value).toBe('authorization')
    // Adding compares trimmed keys too.
    type(group.querySelector<HTMLInputElement>('[aria-label="New Default call metadata key"]')!, ' tenant')
    expect(button('Add metadata').disabled).toBe(true)
  })

  it('keeps renaming the same JMS property row when the new key is integer-like', () => {
    let current = script('jms-solace', { jms: { provider: 'solace', properties: { a: 'x', b: 'y' } } })
    const onUpdateField = vi.fn((path: string, value: unknown) => {
      if (path === 'config.jms') {
        current = { ...current, config: { ...current.config, jms: value as ScriptDefinition['config']['jms'] } }
        render(current, 'jms', 'timeouts', onUpdateField)
      }
    })
    render(current, 'jms', 'timeouts', onUpdateField)
    openGroup('protocol_behavior_session')
    const group = () => container.querySelector('[data-catalog-path="config.jms.properties"]')!
    const key = (row: number) => group().querySelector<HTMLInputElement>(`[aria-label="Connection properties key ${row}"]`)!
    const val = (row: number) => group().querySelector<HTMLInputElement>(`[aria-label="Connection properties value ${row}"]`)!
    type(key(2), '')
    type(key(2), '1')
    expect(current.config.jms?.properties).toEqual({ a: 'x', 1: 'y' })
    // The row being edited stays in place, with no duplicate-key alert.
    expect(key(2).value).toBe('1')
    expect(val(2).value).toBe('y')
    expect(key(1).value).toBe('a')
    expect(group().querySelector('[role="alert"]')).toBeNull()
    type(key(2), '12')
    expect(current.config.jms?.properties).toEqual({ a: 'x', 12: 'y' })
    expect(key(1).value).toBe('a')
    expect(key(2).value).toBe('12')
    expect(val(2).value).toBe('y')
  })

  it('offers Event Hubs partition-tail settings only in processor mode or when already stored', () => {
    render(script('eventhubs', { eventhubs: {} }), 'eventhubs')
    expect(container.querySelector('[data-catalog-path="config.eventhubs.tail_poll_interval_ms"]')).toBeNull()
    expect(container.querySelector('[data-catalog-path="config.eventhubs.observe_partition_tail"]')).toBeNull()
    render(script('eventhubs', { eventhubs: { consumer_mode: 'exclusive' } }), 'eventhubs')
    expect(container.querySelector('[data-catalog-path="config.eventhubs.tail_poll_interval_ms"]')).toBeNull()
    expect(container.querySelector('[data-catalog-path="config.eventhubs.observe_partition_tail"]')).toBeNull()

    const onUpdateField = render(script('eventhubs', { eventhubs: { consumer_mode: 'processor' } }), 'eventhubs')
    expect(field('config.eventhubs.tail_poll_interval_ms').min).toBe('10000')
    type(field('config.eventhubs.tail_poll_interval_ms'), '15000')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.eventhubs', { consumer_mode: 'processor', tail_poll_interval_ms: 15000 })
    expect(container.querySelector('[data-catalog-path="config.eventhubs.observe_partition_tail"]')).not.toBeNull()

    // A stored value the validator rejects in observer mode stays visible and clearable.
    const stored = render(script('eventhubs', { eventhubs: { tail_poll_interval_ms: 20000, observe_partition_tail: true } }), 'eventhubs')
    type(field('config.eventhubs.tail_poll_interval_ms'), '')
    expect(stored).toHaveBeenLastCalledWith('config.eventhubs', { tail_poll_interval_ms: undefined, observe_partition_tail: true })
    expect(container.querySelector('[data-catalog-path="config.eventhubs.observe_partition_tail"]')).not.toBeNull()
  })

  it('reveals Event Hubs processor fields and edits them without dropping the block', () => {
    const onUpdateField = render(script('eventhubs', { eventhubs: { namespace: 'ns.servicebus.windows.net', consumer_mode: 'processor' } }), 'eventhubs')
    type(field('config.eventhubs.checkpoint_container_url'), 'https://acct.blob.core.windows.net/cp')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.eventhubs', { namespace: 'ns.servicebus.windows.net', consumer_mode: 'processor', checkpoint_container_url: 'https://acct.blob.core.windows.net/cp' })
    expect(container.querySelector('[data-catalog-path="config.eventhubs.owner_level"]')).toBeNull()

    render(script('eventhubs', { eventhubs: { consumer_mode: 'exclusive' } }), 'eventhubs', 'timeouts', onUpdateField)
    type(field('config.eventhubs.owner_level'), '3')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.eventhubs', { consumer_mode: 'exclusive', owner_level: 3 })
  })

  it('edits gRPC metadata and shows unset reflection as off', () => {
    const onUpdateField = render(script('grpc', { base_url: 'dns:///api:443', grpc: { authority: 'api.example.test' } }), 'grpc')
    openGroup('protocol_behavior_session')
    const reflection = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')).find(input => input.closest('label')?.textContent?.includes('Use gRPC server reflection'))!
    expect(reflection.checked).toBe(false)
    const group = container.querySelector('[data-catalog-path="config.grpc.metadata"]')!
    type(group.querySelector<HTMLInputElement>('[aria-label="New Default call metadata key"]')!, 'authorization')
    type(group.querySelector<HTMLInputElement>('[aria-label="New Default call metadata value"]')!, 'Bearer {{secret.API_TOKEN}}')
    click(button('Add metadata'))
    expect(onUpdateField).toHaveBeenLastCalledWith('config.grpc', { authority: 'api.example.test', metadata: { authorization: 'Bearer {{secret.API_TOKEN}}' } })
  })

  it('edits SMTP sender and recipients for network scripts and keeps a typed new line', () => {
    const onUpdateField = render(script('network', { network: { subprotocol: 'smtp', host: 'mail' } }), 'network')
    type(field('config.network.from'), 'load@example.test')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.network', { subprotocol: 'smtp', host: 'mail', from: 'load@example.test' })
    const to = field<HTMLTextAreaElement>('config.network.to', 'textarea')
    type(to, 'ops@example.test\n')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.network', { subprotocol: 'smtp', host: 'mail', to: ['ops@example.test'] })
    // The parent echoes the stored list back; the typed new line survives.
    render(script('network', { network: { subprotocol: 'smtp', host: 'mail', to: ['ops@example.test'] } }), 'network', 'timeouts', onUpdateField)
    expect(field<HTMLTextAreaElement>('config.network.to', 'textarea').value).toBe('ops@example.test\n')
    expect(field('config.network.password').type).toBe('text')

    render(script('network', { network: { subprotocol: 'tcp' } }), 'network')
    expect(container.querySelector('[data-testid="network-smtp-defaults"]')).toBeNull()
  })

  it('treats a stored upper-case SMTP subprotocol as SMTP, as validation does', () => {
    render(script('network', { network: { subprotocol: 'SMTP', host: 'mail' } }), 'network')
    openGroup('protocol_behavior_session')
    expect(container.querySelector('[data-testid="network-smtp-defaults"]')).not.toBeNull()
    render(script('network', { network: { subprotocol: 'SMTP', host: 'mail' } }), 'script_config')
    const subprotocol = field<HTMLSelectElement>('config.network.subprotocol', 'select')
    expect(subprotocol.value).toBe('SMTP')
    expect(subprotocol.selectedOptions[0]?.textContent).toBe('SMTP')
    expect(Array.from(subprotocol.options).some(option => option.textContent?.includes('not supported'))).toBe(false)
  })
})

describe('Java Vuser parameter delimiters', () => {
  it('edits both braces and flags a one-sided delimiter', () => {
    const onUpdateField = render(script('java_vuser', { java_vuser: { param_left_brace: '<<' } }), 'java_vuser')
    openGroup('protocol_behavior_session')
    expect(container.querySelector('[data-testid="java-vuser-parameter-braces"] [role="alert"]')?.textContent).toContain('both')
    type(field('config.java_vuser.param_right_brace'), '>>')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.java_vuser.param_right_brace', '>>')
    render(script('java_vuser', { java_vuser: { param_left_brace: '<<', param_right_brace: '>>' } }), 'java_vuser', 'timeouts', onUpdateField)
    expect(container.querySelector('[data-testid="java-vuser-parameter-braces"] [role="alert"]')).toBeNull()
  })
})

describe('HTTP mutual TLS fields', () => {
  it('writes the client certificate, key and CA paths and clears an emptied one', () => {
    const tls = { min_version: '1.2' }
    const onUpdateField = render(script('http', { http: { tls } }), 'http', 'tls')
    type(field('config.http.tls.client_cert_file'), '/certs/client.pem')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.http', { tls: { ...tls, client_cert_file: '/certs/client.pem' } })
    type(field('config.http.tls.client_key_file'), '/certs/client.key')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.http', { tls: { ...tls, client_key_file: '/certs/client.key' } })
    type(field('config.http.tls.ca_cert_file'), '/certs/ca.pem')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.http', { tls: { ...tls, ca_cert_file: '/certs/ca.pem' } })

    render(script('http', { http: { tls: { client_cert_file: '/certs/client.pem' } } }), 'http', 'tls', onUpdateField)
    expect(field('config.http.tls.client_cert_file').value).toBe('/certs/client.pem')
    type(field('config.http.tls.client_cert_file'), '')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.http', { tls: { client_cert_file: undefined } })
  })

  it('toggles certificate verification off and back on', () => {
    const onUpdateField = render(script('http', { http: { tls: { client_cert_file: '/certs/client.pem' } } }), 'http', 'tls')
    expect(field('config.http.tls.insecure_skip_verify').checked).toBe(false)
    click(field('config.http.tls.insecure_skip_verify'))
    expect(onUpdateField).toHaveBeenLastCalledWith('config.http', { tls: { client_cert_file: '/certs/client.pem', insecure_skip_verify: true } })
    render(script('http', { http: { tls: { insecure_skip_verify: true } } }), 'http', 'tls', onUpdateField)
    expect(field('config.http.tls.insecure_skip_verify').checked).toBe(true)
    click(field('config.http.tls.insecure_skip_verify'))
    expect(onUpdateField).toHaveBeenLastCalledWith('config.http', { tls: { insecure_skip_verify: false } })
  })
})

describe('Browser access fields', () => {
  it('writes the browser proxy and credentials to config.browser only', () => {
    const onUpdateField = render(script('browser', { browser: { engine: 'chromium' }, http: { proxy_mode: 'custom', proxy: { url: 'http://http-proxy:8080' } } }), 'http', 'browser')
    type(field('config.browser.proxy.server'), 'http://browser-proxy:3128')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.browser', { engine: 'chromium', proxy: { server: 'http://browser-proxy:3128' } })
    expect(onUpdateField.mock.calls.every(([path]) => path === 'config.browser')).toBe(true)
    type(field('config.browser.http_credentials.password'), '{{secret.BASIC_PW}}')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.browser', { engine: 'chromium', http_credentials: { password: '{{secret.BASIC_PW}}' } })
  })

  it('removes the proxy block when its last field is cleared and edits client certificates', () => {
    const onUpdateField = render(script('browser', { browser: { proxy: { server: 'http://p:1' }, locale: 'en-US' } }), 'http', 'browser')
    type(field('config.browser.proxy.server'), '')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.browser', { locale: 'en-US' })
    click(button('Add client certificate'))
    expect(onUpdateField).toHaveBeenLastCalledWith('config.browser', { proxy: { server: 'http://p:1' }, locale: 'en-US', client_certificates: [{}] })

    render(script('browser', { browser: { client_certificates: [{ origin: 'https://mtls', passphrase: 'imported' }] } }), 'http', 'browser', onUpdateField)
    const passphrase = container.querySelector<HTMLInputElement>('input[aria-label="Certificate 1 passphrase"]')!
    expect(passphrase.type).toBe('text')
    expect(passphrase.value).toBe('imported')
    click(button('Remove certificate 1'))
    expect(onUpdateField).toHaveBeenLastCalledWith('config.browser', {})
  })

  it('is not rendered for HTTP scripts, which have no Browser sub-tab', () => {
    render(script('http', { browser: { locale: 'en-US' } }), 'http', 'browser')
    expect(container.querySelector('[data-testid="browser-access-fields"]')).toBeNull()
  })
})

describe('Appium secret references', () => {
  it('names the project secrets the server URL and capabilities reference', () => {
    act(() => root.render(<AppiumRuntimeFields config={{ server_url: 'https://{{secret.CLOUD_USER}}:{{secret.CLOUD_KEY}}@hub/wd/hub', capabilities: { 'appium:app': '{{secret.APP_URL}}' } }} appUpload={{ uploading: '', error: '', upload: vi.fn() }} onChange={vi.fn()} />))
    const notes = Array.from(container.querySelectorAll('[data-secret-reference-note]')).map(note => note.textContent)
    expect(notes[0]).toContain('CLOUD_USER, CLOUD_KEY')
    expect(notes[1]).toContain('APP_URL')
    // The reference text itself stays as written.
    expect(container.querySelector<HTMLInputElement>('input')!.value).toBe('https://{{secret.CLOUD_USER}}:{{secret.CLOUD_KEY}}@hub/wd/hub')
  })
})

describe('WebSocket runtime section', () => {
  function reconnectBox(): HTMLInputElement {
    const label = Array.from(container.querySelectorAll('label')).find(candidate => candidate.textContent?.includes('Reconnect on unexpected close'))
    expect(label).toBeTruthy()
    return label!.querySelector('input')!
  }
  const summary = () => Array.from(container.querySelectorAll('.section-toggle'))
    .find(toggle => toggle.querySelector('.section-label')?.textContent === 'WebSocket runtime')
    ?.querySelector('.section-summary')?.textContent

  it('shows reconnect on when unset, as the engine runs it, in both the summary and the checkbox', () => {
    render(script('websocket', {}), 'websocket')
    expect(reconnectBox().checked).toBe(true)
    expect(summary()).toBe('Reconnect enabled')
  })

  it('saves an explicit false and reads it back as a single connection', () => {
    const onUpdateField = render(script('websocket', { websocket: { reconnect: true } }), 'websocket')
    click(reconnectBox())
    expect(onUpdateField).toHaveBeenLastCalledWith('config.websocket', { reconnect: false })
    render(script('websocket', { websocket: { reconnect: false } }), 'websocket')
    expect(reconnectBox().checked).toBe(false)
    expect(summary()).toBe('Single connection')
  })
})

// What an app upload answers beside the file name: the file picker sets them, no input shows them.
const APP_UPLOAD_FIELDS: Record<string, string> = Object.fromEntries(
  ['sha256', 'size_bytes', 'storage_ref'].map(name => [`config.appium.app.file.${name}`, 'set by the app file upload']),
)

describe('native protocol Author sections render catalog fields in their catalog group', () => {
  // Each field sits under the data-canonical-group sub-group its catalog
  // group names, inside its protocol's section; the fields that are the
  // script's target sit with the script settings (Target & identity).
  const cases: Array<{ protocol: string; section: RuntimeSettingsSectionId; prefix: string; testId: string; targetFields: string[]; config: Partial<ScriptDefinition['config']> }> = [
    { protocol: 'websocket', section: 'websocket', prefix: 'config.websocket.', testId: 'websocket-runtime-section', targetFields: [], config: {} },
    { protocol: 'database', section: 'database', prefix: 'config.database.', testId: 'database-runtime-section', targetFields: ['config.database.driver'], config: { database: { driver: 'sqlite' } } },
    { protocol: 'network', section: 'network', prefix: 'config.network.', testId: 'network-runtime-section', targetFields: ['config.network.subprotocol', 'config.network.host', 'config.network.port'], config: { network: { subprotocol: 'smtp' } } },
    { protocol: 'appium', section: 'appium', prefix: 'config.appium.', testId: 'appium-runtime-section', targetFields: [], config: { appium: { provider: { name: 'browserstack' } } } },
    { protocol: 'appium', section: 'appium', prefix: 'config.appium.', testId: 'appium-runtime-section', targetFields: [], config: { appium: { provider: { name: 'browserstack' }, capabilities: { platformName: 'iOS' } } } },
  ]

  it.each(cases)('lays out every $protocol catalog field under its catalog group ($config.appium.capabilities.platformName)', ({ protocol, section, prefix, testId, targetFields, config }) => {
    render(script(protocol, config), section)
    // Each canonical group shows the section's part of that group only.
    const rendered = new Map<string, string | undefined>()
    let shown = 0
    for (const groupId of CANONICAL_RUNTIME_GROUP_IDS) {
      openGroup(groupId)
      const body = container.querySelector(`[data-testid="${testId}"]`)
      if (!body) continue // groups that hold none of the section's settings do not show it
      shown++
      for (const element of Array.from(body.querySelectorAll('[data-catalog-path]'))) {
        const group = element.closest('[data-canonical-group]')?.getAttribute('data-canonical-group') ?? undefined
        expect(group, `${element.getAttribute('data-catalog-path')} shown under ${groupId}`).toBe(groupId)
        rendered.set(element.getAttribute('data-catalog-path')!, group)
      }
    }
    expect(shown, testId).toBeGreaterThan(1)
    const problems: string[] = []
    for (const [path, group] of rendered) {
      const catalog = runtimeConfigField(path)
      if (!catalog) problems.push(`${path}: not a catalog path`)
      else if (catalog.group !== group) problems.push(`${path}: rendered under ${group}, catalog group ${catalog.group}`)
    }
    expect(problems).toEqual([])

    render(script(protocol, config), 'script_config')
    for (const path of targetFields) {
      expect(container.querySelector(`[data-catalog-path="${path}"]`), path).not.toBeNull()
      expect(runtimeConfigField(path)?.group, path).toBe('target_identity')
    }
    const missing = RUNTIME_CONFIG_FIELDS.map(field => field.path)
      .filter(path => path.startsWith(prefix) && !rendered.has(path) && !targetFields.includes(path) && !(path in APP_UPLOAD_FIELDS))
    expect(missing).toEqual([])
  })
})

describe('native protocol sections cover their catalog fields', () => {
  // Each Author native protocol section renders every author-scoped catalog path of its prefix,
  // across the sections that hold them, except the listed ones (with the reason).
  const COVERAGE: ReadonlyArray<{ prefix: string; value: ScriptDefinition; sections: RuntimeSettingsSectionId[]; notRendered: Record<string, string> }> = [
    { prefix: 'config.jms.', value: script('jms-solace', { jms: { provider: 'solace' } }), sections: ['script_config', 'jms'], notRendered: {
      'config.jms.provider': 'derived from the script protocol, never edited',
    } },
    { prefix: 'config.eventhubs.', value: script('eventhubs', { eventhubs: { consumer_mode: 'processor' } }), sections: ['eventhubs'], notRendered: {
      'config.eventhubs.owner_level': 'exclusive consumer mode only',
    } },
    { prefix: 'config.grpc.', value: script('grpc', {}), sections: ['grpc'], notRendered: {} },
    { prefix: 'config.websocket.', value: script('websocket', {}), sections: ['websocket'], notRendered: {} },
    { prefix: 'config.database.', value: script('database', { database: {} }), sections: ['script_config', 'database'], notRendered: {} },
    { prefix: 'config.network.', value: script('network', { network: { subprotocol: 'smtp' } }), sections: ['script_config', 'network'], notRendered: {} },
    { prefix: 'config.appium.', value: script('appium', { appium: { provider: { name: 'browserstack' } } }), sections: ['appium'], notRendered: APP_UPLOAD_FIELDS },
  ]

  for (const { prefix, value, sections, notRendered } of COVERAGE) {
    it(`renders every author ${prefix}* catalog path`, () => {
      const rendered = new Set<string>()
      for (const section of sections) {
        render(value, section)
        // A section lays its fields out across the canonical groups: walk each one.
        for (const groupId of CANONICAL_RUNTIME_GROUP_IDS) {
          if (!container.querySelector(`[data-testid="runtime-settings-canonical-group-${groupId}"]`)) continue
          openGroup(groupId)
          container.querySelectorAll('[data-catalog-path]').forEach(node => rendered.add(node.getAttribute('data-catalog-path')!))
        }
      }
      const catalog = RUNTIME_CONFIG_FIELDS.filter(entry => entry.path.startsWith(prefix) && entry.scopes.includes('author')).map(entry => entry.path)
      expect(catalog.length).toBeGreaterThan(0)
      expect(catalog.filter(path => !rendered.has(path)).sort()).toEqual(Object.keys(notRendered).sort())
    })
  }
})

describe('native protocol section write paths', () => {
  type Edit = { kind: 'text' | 'number' | 'milliseconds' | 'lines'; input: string } | { kind: 'checkbox' }
  // One row per control the other tests do not edit: the protocol block it writes and what lands there.
  const CASES: ReadonlyArray<{ value: ScriptDefinition; section: RuntimeSettingsSectionId; path: string; edit: Edit; call: [string, unknown] }> = [
    { value: script('jms-solace', { jms: { provider: 'solace' } }), section: 'jms', path: 'config.jms.client_id', edit: { kind: 'text', input: 'perf-client' }, call: ['config.jms', { provider: 'solace', client_id: 'perf-client' }] },
    { value: script('jms-solace', { jms: { provider: 'solace' } }), section: 'jms', path: 'config.jms.message_vpn', edit: { kind: 'text', input: 'perf' }, call: ['config.jms', { provider: 'solace', message_vpn: 'perf' }] },
    { value: script('jms-solace', { jms: { provider: 'solace' } }), section: 'jms', path: 'config.jms.destination', edit: { kind: 'text', input: 'orders.in' }, call: ['config.jms', { provider: 'solace', destination: 'orders.in' }] },
    { value: script('jms-solace', { jms: { provider: 'solace' } }), section: 'jms', path: 'config.jms.reply_to', edit: { kind: 'text', input: 'orders.reply' }, call: ['config.jms', { provider: 'solace', reply_to: 'orders.reply' }] },
    { value: script('jms-solace', { jms: { provider: 'solace' } }), section: 'jms', path: 'config.jms.timeout_ms', edit: { kind: 'milliseconds', input: '7000' }, call: ['config.jms', { provider: 'solace', timeout_ms: 7000 }] },
    { value: script('jms-solace', { jms: { provider: 'solace' } }), section: 'jms', path: 'config.jms.tls.ca_cert_secret', edit: { kind: 'text', input: 'broker-ca' }, call: ['config.jms', { provider: 'solace', tls: { ca_cert_secret: 'broker-ca' } }] },
    { value: script('jms-solace', { jms: { provider: 'solace' } }), section: 'jms', path: 'config.jms.tls.trust_store_ref', edit: { kind: 'text', input: 'trust.jks' }, call: ['config.jms', { provider: 'solace', tls: { trust_store_ref: 'trust.jks' } }] },
    { value: script('jms-solace', { jms: { provider: 'solace' } }), section: 'jms', path: 'config.jms.tls.insecure_skip_verify', edit: { kind: 'checkbox' }, call: ['config.jms', { provider: 'solace', tls: { insecure_skip_verify: true } }] },
    { value: script('eventhubs', { eventhubs: {} }), section: 'eventhubs', path: 'config.eventhubs.partition_key', edit: { kind: 'text', input: '{{customer_id}}' }, call: ['config.eventhubs', { partition_key: '{{customer_id}}' }] },
    { value: script('eventhubs', { eventhubs: {} }), section: 'eventhubs', path: 'config.eventhubs.partition_id', edit: { kind: 'text', input: '3' }, call: ['config.eventhubs', { partition_id: '3' }] },
    { value: script('eventhubs', { eventhubs: {} }), section: 'eventhubs', path: 'config.eventhubs.consumer_group', edit: { kind: 'text', input: 'perf' }, call: ['config.eventhubs', { consumer_group: 'perf' }] },
    { value: script('eventhubs', { eventhubs: {} }), section: 'eventhubs', path: 'config.eventhubs.timeout_ms', edit: { kind: 'milliseconds', input: '9000' }, call: ['config.eventhubs', { timeout_ms: 9000 }] },
    { value: script('grpc', { grpc: {} }), section: 'grpc', path: 'config.grpc.timeout_ms', edit: { kind: 'milliseconds', input: '12000' }, call: ['config.grpc', { timeout_ms: 12000 }] },
    { value: script('grpc', { grpc: {} }), section: 'grpc', path: 'config.grpc.max_recv_msg_size', edit: { kind: 'number', input: '8388608' }, call: ['config.grpc', { max_recv_msg_size: 8388608 }] },
    { value: script('grpc', { grpc: {} }), section: 'grpc', path: 'config.grpc.authority', edit: { kind: 'text', input: 'api.example.test' }, call: ['config.grpc', { authority: 'api.example.test' }] },
    { value: script('grpc', { grpc: {} }), section: 'grpc', path: 'config.grpc.proto_files', edit: { kind: 'lines', input: 'a.proto\nb.proto' }, call: ['config.grpc', { proto_files: ['a.proto', 'b.proto'] }] },
    { value: script('grpc', { grpc: {} }), section: 'grpc', path: 'config.grpc.plain_text', edit: { kind: 'checkbox' }, call: ['config.grpc', { plain_text: true }] },
    { value: script('websocket', { websocket: {} }), section: 'websocket', path: 'config.websocket.callback_interval_ms', edit: { kind: 'number', input: '250' }, call: ['config.websocket', { callback_interval_ms: 250 }] },
    { value: script('websocket', { websocket: {} }), section: 'websocket', path: 'config.websocket.read_timeout_ms', edit: { kind: 'milliseconds', input: '45000' }, call: ['config.websocket', { read_timeout_ms: 45000 }] },
    { value: script('websocket', { websocket: {} }), section: 'websocket', path: 'config.websocket.write_timeout_ms', edit: { kind: 'milliseconds', input: '4000' }, call: ['config.websocket', { write_timeout_ms: 4000 }] },
    { value: script('websocket', { websocket: {} }), section: 'websocket', path: 'config.websocket.max_message_size', edit: { kind: 'number', input: '2097152' }, call: ['config.websocket', { max_message_size: 2097152 }] },
    { value: script('websocket', { websocket: {} }), section: 'websocket', path: 'config.websocket.subprotocol', edit: { kind: 'text', input: 'graphql-transport-ws' }, call: ['config.websocket', { subprotocol: 'graphql-transport-ws' }] },
    { value: script('websocket', { websocket: {} }), section: 'websocket', path: 'config.websocket.origin', edit: { kind: 'text', input: 'https://app.example.test' }, call: ['config.websocket', { origin: 'https://app.example.test' }] },
    { value: script('websocket', { websocket: {} }), section: 'websocket', path: 'config.websocket.compression', edit: { kind: 'checkbox' }, call: ['config.websocket', { compression: true }] },
    { value: script('database', { database: { driver: 'sqlite' } }), section: 'database', path: 'config.database.query_timeout_ms', edit: { kind: 'milliseconds', input: '20000' }, call: ['config.database', { driver: 'sqlite', query_timeout_ms: 20000 }] },
    { value: script('database', { database: { driver: 'sqlite' } }), section: 'database', path: 'config.database.max_rows', edit: { kind: 'number', input: '500' }, call: ['config.database', { driver: 'sqlite', max_rows: 500 }] },
    { value: script('database', { database: { driver: 'sqlite' } }), section: 'database', path: 'config.database.max_open_conns', edit: { kind: 'number', input: '8' }, call: ['config.database', { driver: 'sqlite', max_open_conns: 8 }] },
    { value: script('database', { database: { driver: 'sqlite' } }), section: 'database', path: 'config.database.max_idle_conns', edit: { kind: 'number', input: '4' }, call: ['config.database', { driver: 'sqlite', max_idle_conns: 4 }] },
    { value: script('network', { network: { subprotocol: 'tcp' } }), section: 'script_config', path: 'config.network.host', edit: { kind: 'text', input: 'mail.example.test' }, call: ['config.network.host', 'mail.example.test'] },
    { value: script('network', { network: { subprotocol: 'tcp' } }), section: 'script_config', path: 'config.network.port', edit: { kind: 'number', input: '2525' }, call: ['config.network.port', 2525] },
    { value: script('network', { network: { subprotocol: 'tcp' } }), section: 'network', path: 'config.network.address', edit: { kind: 'text', input: '127.0.0.1:2525' }, call: ['config.network', { subprotocol: 'tcp', address: '127.0.0.1:2525' }] },
    { value: script('network', { network: { subprotocol: 'tcp' } }), section: 'network', path: 'config.network.timeout_ms', edit: { kind: 'milliseconds', input: '3000' }, call: ['config.network', { subprotocol: 'tcp', timeout_ms: 3000 }] },
    { value: script('network', { network: { subprotocol: 'tcp' } }), section: 'network', path: 'config.network.tls', edit: { kind: 'checkbox' }, call: ['config.network', { subprotocol: 'tcp', tls: true }] },
    { value: script('network', { network: { subprotocol: 'tcp' } }), section: 'network', path: 'config.network.username', edit: { kind: 'text', input: 'bind' }, call: ['config.network', { subprotocol: 'tcp', username: 'bind' }] },
    { value: script('network', { network: { subprotocol: 'tcp' } }), section: 'network', path: 'config.network.base_dn', edit: { kind: 'text', input: 'dc=example,dc=test' }, call: ['config.network', { subprotocol: 'tcp', base_dn: 'dc=example,dc=test' }] },
    { value: script('appium', { appium: { server_url: 'http://127.0.0.1:4723' } }), section: 'appium', path: 'config.appium.session_timeout_ms', edit: { kind: 'milliseconds', input: '120000' }, call: ['config.appium', { server_url: 'http://127.0.0.1:4723', session_timeout_ms: 120000 }] },
    { value: script('appium', { appium: { server_url: 'http://127.0.0.1:4723' } }), section: 'appium', path: 'config.appium.element_timeout_ms', edit: { kind: 'milliseconds', input: '20000' }, call: ['config.appium', { server_url: 'http://127.0.0.1:4723', element_timeout_ms: 20000 }] },
  ]

  for (const { value, section, path, edit, call } of CASES) {
    it(`writes ${path}`, () => {
      const onUpdateField = render(value, section)
      if (edit.kind === 'checkbox') click(field(path))
      else type(field<HTMLInputElement | HTMLTextAreaElement>(path, edit.kind === 'lines' ? 'textarea' : 'input'), edit.input)
      expect(onUpdateField).toHaveBeenLastCalledWith(...call)
    })
  }
})
