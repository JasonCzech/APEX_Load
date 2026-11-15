// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { SoapRuntimeSection } from './ScriptRuntimeSettingsProtocolSections'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root
let latest: ScriptDefinition

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

// Mirrors ScriptEditor.updateField: a dot path write that creates missing parents.
function setPath(script: ScriptDefinition, path: string, value: unknown): ScriptDefinition {
  const next = JSON.parse(JSON.stringify(script)) as ScriptDefinition
  const keys = path.split('.')
  let obj = next as unknown as Record<string, unknown>
  for (let i = 0; i < keys.length - 1; i++) {
    const current = obj[keys[i]]
    if (!current || typeof current !== 'object' || Array.isArray(current)) obj[keys[i]] = {}
    obj = obj[keys[i]] as Record<string, unknown>
  }
  obj[keys[keys.length - 1]] = value
  return JSON.parse(JSON.stringify(next)) as ScriptDefinition
}

function Harness({ initial }: { initial: ScriptDefinition }) {
  const [script, setScript] = useState(initial)
  latest = script
  return (
    <SoapRuntimeSection
      script={script}
      sectionIsActive={() => true}
      onSelectSection={() => {}}
      onUpdateField={(path, value) => setScript(prev => setPath(prev, path, value))}
    />
  )
}

function soapScript(soap: NonNullable<ScriptDefinition['config']['soap']> = { fault_handling: {} }): ScriptDefinition {
  return { name: 'soap', version: '1', protocol: 'soap', actions: [], config: { base_url: 'https://soap.example.test', soap } }
}

function render(initial: ScriptDefinition) {
  act(() => root.render(<Harness initial={initial} />))
}

function checkbox(label: string): HTMLInputElement {
  const node = Array.from(container.querySelectorAll<HTMLLabelElement>('label.checkbox-label'))
    .find(candidate => candidate.textContent?.trim() === label)?.querySelector('input')
  expect(node, label).toBeTruthy()
  return node as HTMLInputElement
}

function click(input: HTMLInputElement) {
  act(() => input.click())
}

function type(input: HTMLInputElement, value: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

function usernameInput(): HTMLInputElement {
  const node = container.querySelector<HTMLInputElement>('input[placeholder="service-user"]')
  expect(node).not.toBeNull()
  return node!
}

describe('SoapRuntimeSection WS-Security', () => {
  it('leaves no username token behind after a nonce toggle or a cleared username', () => {
    render(soapScript())
    click(checkbox('Include WS-Security nonce'))
    expect(latest.config.soap?.ws_security).toEqual({ username_token: { nonce: true } })
    click(checkbox('Include WS-Security nonce'))
    expect(latest.config.soap?.ws_security).toBeUndefined()

    type(usernameInput(), 'svc')
    expect(latest.config.soap?.ws_security?.username_token?.username).toBe('svc')
    type(usernameInput(), '')
    expect(latest.config.soap && 'ws_security' in latest.config.soap).toBe(false)
  })

  it('turns the timestamp on and off with a control, and shows TTL only while it is on', () => {
    render(soapScript())
    expect(container.querySelector('input[aria-label="Timestamp TTL (seconds)"]')).toBeNull()
    expect(container.textContent).toContain('No wsu:Timestamp header is sent.')

    click(checkbox('Send WS-Security timestamp'))
    expect(latest.config.soap?.ws_security).toEqual({ timestamp: {} })
    expect(container.textContent).toContain('300 s (5 min), the default')

    const ttl = container.querySelector<HTMLInputElement>('input[aria-label="Timestamp TTL (seconds)"]')!
    expect(ttl).not.toBeNull()
    type(ttl, '120')
    expect(latest.config.soap?.ws_security).toEqual({ timestamp: { ttl_seconds: 120 } })
    // 0 is not "off": it keeps the timestamp on with the runtime default.
    type(ttl, '0')
    expect(latest.config.soap?.ws_security).toEqual({ timestamp: {} })

    click(checkbox('Send WS-Security timestamp'))
    expect(latest.config.soap && 'ws_security' in latest.config.soap).toBe(false)
  })

  it('keeps a configured username token when the timestamp is turned off', () => {
    render(soapScript({ fault_handling: {}, ws_security: { username_token: { username: 'svc', password: '{{secret.P}}' }, timestamp: { ttl_seconds: 60 } } }))
    click(checkbox('Send WS-Security timestamp'))
    expect(latest.config.soap?.ws_security).toEqual({ username_token: { username: 'svc', password: '{{secret.P}}' } })
  })
})

describe('SoapRuntimeSection namespaces', () => {
  function prefix(index: number): HTMLInputElement {
    const node = container.querySelector<HTMLInputElement>(`input[aria-label="Namespace ${index} prefix"]`)
    expect(node, `prefix ${index}`).not.toBeNull()
    return node!
  }

  function typeKeys(input: HTMLInputElement, text: string) {
    for (const character of text) type(input, input.value + character)
  }

  function backspace(input: HTMLInputElement) {
    type(input, input.value.slice(0, -1))
  }

  it('keeps the same focused prefix input and the row order while a prefix is typed', () => {
    render(soapScript({ namespaces: { inv: 'urn:inv', ord: 'urn:ord' } }))
    const input = prefix(1)
    act(() => input.focus())
    typeKeys(input, 'x2')
    expect(input.isConnected).toBe(true)
    expect(document.activeElement).toBe(input)
    expect(Object.entries(latest.config.soap?.namespaces || {})).toEqual([['invx2', 'urn:inv'], ['ord', 'urn:ord']])
  })

  it('refuses a prefix another namespace uses and keeps both namespaces', () => {
    render(soapScript({ namespaces: { ns1: 'urn:a', ns: 'urn:keep' } }))
    const input = prefix(1)
    backspace(input)
    expect(input.value).toBe('ns')
    expect(input.getAttribute('aria-invalid')).toBe('true')
    const error = document.getElementById(input.getAttribute('aria-describedby') || '')
    expect(error?.textContent).toBe('Prefix "ns" is already used.')
    expect(latest.config.soap?.namespaces).toEqual({ ns1: 'urn:a', ns: 'urn:keep' })
    typeKeys(input, '2')
    expect(latest.config.soap?.namespaces).toEqual({ ns2: 'urn:a', ns: 'urn:keep' })
    expect(input.getAttribute('aria-invalid')).toBeNull()
  })

  it('refuses an empty prefix instead of storing an empty key', () => {
    render(soapScript({ namespaces: { ord: 'urn:ord' } }))
    const input = prefix(1)
    type(input, '')
    expect(container.textContent).toContain('A namespace prefix is required.')
    expect(latest.config.soap?.namespaces).toEqual({ ord: 'urn:ord' })
    act(() => input.dispatchEvent(new FocusEvent('focusout', { bubbles: true })))
    expect(input.value).toBe('')
    expect(container.textContent).toContain('A namespace prefix is required.')
  })

  it('names the row inputs and the remove button', () => {
    render(soapScript({ namespaces: { ord: 'urn:ord' } }))
    expect(container.querySelector('input[aria-label="Namespace 1 URI"]')).not.toBeNull()
    const remove = container.querySelector<HTMLButtonElement>('button[aria-label="Remove namespace ord"]')
    expect(remove).not.toBeNull()
    act(() => remove!.click())
    expect(latest.config.soap?.namespaces).toEqual({})
  })

  it('does not add a namespace whose prefix is already used', () => {
    render(soapScript({ namespaces: { ord: 'urn:ord' } }))
    type(container.querySelector<HTMLInputElement>('input[aria-label="Namespace prefix"]')!, 'ord')
    const add = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Add namespace')!
    expect(add.disabled).toBe(true)
    expect(container.textContent).toContain('Prefix "ord" is already used.')
  })
})
