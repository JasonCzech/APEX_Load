// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import MapOverrideEditor from './MapOverrideEditor'
import { type ProtocolOverrideFieldSpec } from '../runtime-settings/protocolOverrideFieldSpecs'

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

function render(spec: ProtocolOverrideFieldSpec, effective: Record<string, unknown>) {
  act(() => {
    root.render(
      <MapOverrideEditor
        spec={spec}
        effective={effective}
        inherited={{}}
        overridden={() => true}
        setPath={() => {}}
        resetPath={() => {}}
      />,
    )
  })
}

const warnings = () => Array.from(container.querySelectorAll('[data-testid="map-override-case-variant-warning"]')).map(node => node.textContent)

describe('MapOverrideEditor case-variant keys', () => {
  it('says case-variant keys of a case-sensitive map stay separate', () => {
    render({ path: 'jms.properties', label: 'JMS connection properties', kind: 'map', group: 'JMS', credentialKeys: 'setting' }, { clientID: 'a', ClientID: 'b', other: 'c' })
    expect(warnings()).toEqual(['clientID, ClientID differ only in letter case. They are kept as separate keys.'])
  })

  it('warns that case-variant gRPC metadata names are one name a plan refuses', () => {
    render({ path: 'grpc.metadata', label: 'Default gRPC metadata', kind: 'map', group: 'gRPC', credentialKeys: 'header' }, { 'x-tenant': 'a', 'X-Tenant': 'b' })
    expect(warnings()).toEqual(['x-tenant, X-Tenant are one name in any letter case, so an execution plan refuses them. Keep one.'])
  })

  it('names each group of case-variant keys once', () => {
    render({ path: 'jms.properties', label: 'JMS connection properties', kind: 'map', group: 'JMS', credentialKeys: 'setting' }, { Region: '1', zone: '2', REGION: '3', Zone: '4' })
    expect(warnings()).toEqual([
      'Region, REGION differ only in letter case. They are kept as separate keys.',
      'zone, Zone differ only in letter case. They are kept as separate keys.',
    ])
  })

  it('shows no warning for distinct keys', () => {
    render({ path: 'jms.properties', label: 'JMS connection properties', kind: 'map', group: 'JMS', credentialKeys: 'setting' }, { a: '1', b: '2' })
    expect(warnings()).toEqual([])
  })
})

describe('MapOverrideEditor entry editing', () => {
  const CAPABILITIES: ProtocolOverrideFieldSpec = { path: 'appium.capabilities', label: 'Desired device capabilities', kind: 'capabilities', group: 'Appium', credentialKeys: 'capability' }
  const METADATA: ProtocolOverrideFieldSpec = { path: 'grpc.metadata', label: 'Default gRPC metadata', kind: 'map', group: 'gRPC', credentialKeys: 'header' }
  let written: Record<string, unknown>
  let calls: number

  /** Holds this layer's key overrides; the effective map is the inherited one with them applied. */
  function Stateful({ spec, inherited, initial }: { spec: ProtocolOverrideFieldSpec, inherited: Record<string, unknown>, initial: Record<string, unknown> }) {
    const [own, setOwn] = useState(initial)
    written = own
    const prefix = `${spec.path}.`
    const effective = { ...inherited, ...own }
    return (
      <MapOverrideEditor
        spec={spec}
        effective={effective}
        inherited={inherited}
        overridden={path => Object.prototype.hasOwnProperty.call(own, path.slice(prefix.length))}
        setPath={(path, value) => {
          calls++
          setOwn(current => ({ ...current, [path.slice(prefix.length)]: value }))
        }}
        resetPath={path => setOwn(current => {
          const rest = { ...current }
          delete rest[path.slice(prefix.length)]
          return rest
        })}
      />
    )
  }
  const input = (label: string) => container.querySelector<HTMLInputElement>(`input[aria-label="${label}"]`)!
  function change(element: HTMLInputElement, value: string) {
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(element, value)
      element.dispatchEvent(new Event('input', { bubbles: true }))
    })
  }
  const typeKeys = (element: HTMLInputElement, text: string) => { for (const character of text) change(element, element.value + character) }
  const blur = (element: HTMLInputElement) => act(() => element.dispatchEvent(new FocusEvent('focusout', { bubbles: true })))
  const addButton = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === 'Add entry')!

  beforeEach(() => { calls = 0 })

  it('types a decimal point into a numeric capability', () => {
    act(() => root.render(<Stateful spec={CAPABILITIES} inherited={{}} initial={{ 'appium:scale': 1 }} />))
    const value = input('Desired device capabilities appium:scale value')
    typeKeys(value, '.5')
    expect(value.value).toBe('1.5')
    expect(written['appium:scale']).toBe(1.5)
  })

  it('keeps unparseable number text after the field is left, with an error, and writes nothing', () => {
    act(() => root.render(<Stateful spec={CAPABILITIES} inherited={{}} initial={{ 'appium:newCommandTimeout': 60 }} />))
    const value = input('Desired device capabilities appium:newCommandTimeout value')
    change(value, 'abc')
    blur(value)
    expect(value.value).toBe('abc')
    expect(value.getAttribute('aria-invalid')).toBe('true')
    const error = document.getElementById(value.getAttribute('aria-describedby') || '')
    expect(error?.textContent).toBe('Enter a number.')
    expect(written['appium:newCommandTimeout']).toBe(60)
    change(value, '12')
    expect(written['appium:newCommandTimeout']).toBe(12)
    expect(value.getAttribute('aria-invalid')).toBeNull()
    expect(container.querySelector('.form-error')).toBeNull()
  })

  it('explains why a new JSON capability cannot be added', () => {
    act(() => root.render(<Stateful spec={CAPABILITIES} inherited={{}} initial={{}} />))
    change(input('New Desired device capabilities key'), 'appium:settings')
    act(() => {
      const select = container.querySelector<HTMLSelectElement>('select[aria-label="New Desired device capabilities value type"]')!
      Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(select, 'json')
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const value = input('New Desired device capabilities value')
    change(value, '{')
    expect(addButton().disabled).toBe(true)
    expect(document.getElementById(value.getAttribute('aria-describedby') || '')?.textContent).toBe('Enter valid JSON.')
  })

  it('does not add over a key this layer already sets, a stored credential included', () => {
    act(() => root.render(<Stateful spec={METADATA} inherited={{}} initial={{ authorization: '[REDACTED]' }} />))
    change(input('New Default gRPC metadata key'), 'authorization')
    expect(addButton().disabled).toBe(true)
    expect(container.textContent).toContain('authorization is already set for this layer.')
    act(() => addButton().click())
    expect(calls).toBe(0)
    expect(written).toEqual({ authorization: '[REDACTED]' })
  })

  it('does not add a header name that differs from an existing one only in letter case', () => {
    act(() => root.render(<Stateful spec={METADATA} inherited={{ authorization: 'inherited' }} initial={{}} />))
    change(input('New Default gRPC metadata key'), 'Authorization')
    expect(addButton().disabled).toBe(true)
    expect(container.textContent).toContain('Authorization is the same name as authorization in any letter case.')
  })

  it('still adds an override of a key only a lower layer supplies', () => {
    act(() => root.render(<Stateful spec={METADATA} inherited={{ 'x-tenant': 'base' }} initial={{}} />))
    change(input('New Default gRPC metadata key'), 'x-tenant')
    change(input('New Default gRPC metadata value'), 'perf')
    expect(addButton().disabled).toBe(false)
    act(() => addButton().click())
    expect(written).toEqual({ 'x-tenant': 'perf' })
  })
})

// The value is typed hidden only under a name the server classifies as a
// credential for that map: env names by the env-key rule, protocol
// properties and gRPC metadata by the narrowed setting-name rules.
describe('MapOverrideEditor credential-named keys', () => {
  const inputType = (label: string, key: string) =>
    container.querySelector<HTMLInputElement>(`input[aria-label="${label} ${key} value"]`)?.type

  it('shows session and auth setting names as text and credential nouns hidden', () => {
    render({ path: 'jms.properties', label: 'JMS connection properties', kind: 'map', group: 'JMS', credentialKeys: 'setting' }, {
      Solace_JMS_Authentication_Scheme: 'AUTHENTICATION_SCHEME_BASIC',
      session_token: 'abc123',
    })
    expect(inputType('JMS connection properties', 'Solace_JMS_Authentication_Scheme')).toBe('text')
    expect(inputType('JMS connection properties', 'session_token')).toBe('password')

    render({ path: 'grpc.metadata', label: 'Default gRPC metadata', kind: 'map', group: 'gRPC', credentialKeys: 'header' }, {
      'x-session-affinity': 'blue',
      'x-session-token': 'abc123',
      'x-session-id': 'abc123',
    })
    expect(inputType('Default gRPC metadata', 'x-session-affinity')).toBe('text')
    expect(inputType('Default gRPC metadata', 'x-session-token')).toBe('password')
    expect(inputType('Default gRPC metadata', 'x-session-id')).toBe('password')

    render({ path: 'env', label: 'Environment variables', kind: 'map', credentialKeys: 'setting' }, {
      SESSION_TIMEOUT_MS: '30000',
      SESSION_ID: 'abc123',
    })
    expect(inputType('Environment variables', 'SESSION_TIMEOUT_MS')).toBe('text')
    // An env name keeps the env-key rule: a bare session word is a credential there.
    expect(inputType('Environment variables', 'SESSION_ID')).toBe('password')
  })
})
