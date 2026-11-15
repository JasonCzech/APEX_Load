// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { renderProtocolOverrideFields } from './ProtocolOverrideTab'
import { REDACTED_SECRET } from '../runtime-settings/scenarioOverrideValues'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('renderProtocolOverrideFields run secret hint', () => {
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

  const renderWith = (values: Record<string, string>) => {
    act(() => root.render(<>{renderProtocolOverrideFields({
      section: 'kafka',
      paths: Object.keys(values),
      effectiveAt: path => values[path],
      inheritedAt: () => undefined,
      overridden: path => path in values,
      overrideValue: path => values[path],
      edit: () => {},
      renderField: (path, _label, control) => <div key={path} data-path={path}>{control}</div>,
    })}</>))
  }
  const hint = (path: string) => container.querySelector(`[data-path="${path}"] .runtime-override-run-secret-hint`)

  it('shows the hint for a URL only when it carries a credential', () => {
    renderWith({ 'kafka.schema_registry_url': 'https://registry.example.test:8081' })
    expect(hint('kafka.schema_registry_url')).toBeNull()
    renderWith({ 'kafka.schema_registry_url': 'https://svc:typed-pass@registry.example.test:8081' })
    expect(hint('kafka.schema_registry_url')).not.toBeNull()
    renderWith({ 'kafka.schema_registry_url': REDACTED_SECRET })
    expect(hint('kafka.schema_registry_url')).not.toBeNull()
  })

  it('names byte fields with their unit and reads millisecond fields in seconds', () => {
    renderWith({ 'kafka.max_message_bytes': '1048576', 'kafka.timeout_ms': '45000' })
    expect(container.querySelector('input[aria-label="Maximum record size (bytes)"]')).not.toBeNull()
    const timeout = container.querySelector('[data-path="kafka.timeout_ms"]')!
    expect(timeout.querySelector('span')?.textContent).toContain('(ms)')
    expect(timeout.querySelector('[data-duration-hint]')?.textContent).toBe('45 s')
    expect(container.querySelector('[data-path="kafka.max_message_bytes"] [data-duration-hint]')).toBeNull()
  })

  it('shows a remove-only properties map only while a lower layer supplies an entry, and says what can be done', () => {
    const renderMap = (inherited: Record<string, string>) => act(() => root.render(<>{renderProtocolOverrideFields({
      section: 'kafka',
      paths: ['kafka.properties'],
      effectiveAt: path => path === 'kafka.properties' ? inherited : undefined,
      inheritedAt: path => path === 'kafka.properties' ? inherited : undefined,
      overridden: () => false,
      overrideValue: () => undefined,
      edit: () => {},
      renderField: (path, _label, control) => <div key={path} data-path={path}>{control}</div>,
    })}</>))
    renderMap({})
    expect(container.querySelector('[data-path="kafka.properties"]')).toBeNull()
    renderMap({ 'client.rack': 'eu-1' })
    const map = container.querySelector('[data-path="kafka.properties"]')!
    expect(map).not.toBeNull()
    expect(map.textContent).toContain('use its typed field')
    expect(map.textContent).toContain('remove an inherited property')
    expect(map.textContent).not.toContain('lower layer')
  })
})

describe('renderProtocolOverrideFields provider and mode fields', () => {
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

  const shownPaths = (section: 'jms' | 'eventhubs' | 'network', protocols: string[], effective: Record<string, unknown> = {}, overriddenPaths: string[] = []) => {
    act(() => root.render(<>{renderProtocolOverrideFields({
      section,
      protocols,
      effectiveAt: path => effective[path],
      inheritedAt: path => effective[path],
      overridden: path => overriddenPaths.includes(path),
      overrideValue: () => undefined,
      edit: () => {},
      renderField: (path, _label, control) => <div key={path} data-path={path}>{control}</div>,
    })}</>))
    return Array.from(container.querySelectorAll('[data-path]')).map(node => node.getAttribute('data-path'))
  }

  it('offers the Solace message VPN to Solace groups only, unless this layer overrides it', () => {
    expect(shownPaths('jms', ['jms-solace'])).toContain('jms.message_vpn')
    expect(shownPaths('jms', ['jms-servicebus'])).not.toContain('jms.message_vpn')
    expect(shownPaths('jms', ['jms-servicebus'], {}, ['jms.message_vpn'])).toContain('jms.message_vpn')
  })

  it('offers the topic subscription name to every JMS provider, whose topic consumers need one', () => {
    for (const protocol of ['jms-solace', 'jms-ibmmq', 'jms-servicebus']) {
      expect([protocol, shownPaths('jms', [protocol])]).toEqual([protocol, expect.arrayContaining(['jms.subscription'])])
    }
  })

  it('offers Event Hubs processor and exclusive fields only in their consumer mode', () => {
    const observer = shownPaths('eventhubs', ['eventhubs'])
    expect(observer).not.toContain('eventhubs.checkpoint_container_url')
    expect(observer).not.toContain('eventhubs.processor_max_partitions')
    expect(observer).not.toContain('eventhubs.owner_level')
    const processor = shownPaths('eventhubs', ['eventhubs'], { 'eventhubs.consumer_mode': 'processor' })
    expect(processor).toEqual(expect.arrayContaining(['eventhubs.checkpoint_container_url', 'eventhubs.processor_max_partitions', 'eventhubs.tail_poll_interval_ms']))
    expect(processor).not.toContain('eventhubs.owner_level')
    expect(shownPaths('eventhubs', ['eventhubs'], { 'eventhubs.consumer_mode': 'exclusive' })).toContain('eventhubs.owner_level')
  })

  it('offers the SMTP sender and recipients only to an SMTP network target', () => {
    expect(shownPaths('network', ['network'], { 'network.subprotocol': 'tcp' })).not.toContain('network.from')
    expect(shownPaths('network', ['network'], { 'network.subprotocol': 'smtp' })).toEqual(expect.arrayContaining(['network.from', 'network.to']))
  })
})
