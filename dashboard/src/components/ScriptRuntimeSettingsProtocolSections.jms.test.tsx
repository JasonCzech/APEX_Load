// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { JmsRuntimeSection } from './ScriptRuntimeSettingsProtocolSections'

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

function jmsScript(protocol: string, jms: NonNullable<ScriptDefinition['config']['jms']>): ScriptDefinition {
  return { name: 'JMS', version: '1.0', protocol, config: { base_url: '', jms }, actions: [] }
}

describe('JmsRuntimeSection', () => {
  it.each([
    ['jms-solace', 'solace'],
    ['jms-ibmmq', 'ibmmq'],
    ['jms-servicebus', 'servicebus'],
  ])('shows and edits the topic subscription of a %s script', (protocol, provider) => {
    const onUpdateField = vi.fn()
    act(() => root.render(
      <JmsRuntimeSection
        script={jmsScript(protocol, { destination: 'orders', destination_type: 'topic', subscription: 'orders-audit' })}
        sectionIsActive={section => section === 'jms'}
        onSelectSection={() => {}}
        onUpdateField={onUpdateField}
      />,
    ))
    const input = container.querySelector<HTMLInputElement>('[data-catalog-path="config.jms.subscription"] input')
    expect(input?.value).toBe('orders-audit')
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input!, 'orders-billing')
      input!.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onUpdateField).toHaveBeenLastCalledWith('config.jms', expect.objectContaining({ provider, destination_type: 'topic', subscription: 'orders-billing' }))
  })
})
