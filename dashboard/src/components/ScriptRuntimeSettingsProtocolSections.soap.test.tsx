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
