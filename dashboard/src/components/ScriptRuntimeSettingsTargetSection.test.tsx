// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { ScriptConfigRuntimeSection } from './ScriptRuntimeSettingsTargetSection'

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

function script(protocol: string, config: Partial<ScriptDefinition['config']> = {}, extra: Partial<ScriptDefinition> = {}): ScriptDefinition {
  return { name: 'Section', version: '1.0', protocol, config: { base_url: '', ...config }, actions: [], ...extra }
}

function change(element: HTMLInputElement | HTMLSelectElement, value: string) {
  act(() => {
    const prototype = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
    Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
    element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
  })
}

function mount(value: ScriptDefinition, canEditProtocol = false) {
  const handlers = { onUpdateField: vi.fn(), onUpdateProtocol: vi.fn(), onSelectSection: vi.fn() }
  act(() => root.render(
    <ScriptConfigRuntimeSection script={value} sectionIsActive={section => section === 'script_config'} canEditProtocol={canEditProtocol} {...handlers} />,
  ))
  return handlers
}

describe('ScriptConfigRuntimeSection', () => {
  it('writes the base URL through onUpdateField and offers the protocol select only to a new script', () => {
    const handlers = mount(script('http', { base_url: 'https://old.example.test' }))
    expect(container.querySelector('select[aria-label="Protocol"]')).toBeNull()
    change(container.querySelector<HTMLInputElement>('[data-author-field="base_url"]')!, 'https://new.example.test')
    expect(handlers.onUpdateField).toHaveBeenCalledWith('config.base_url', 'https://new.example.test')

    const editable = mount(script('http'), true)
    change(container.querySelector<HTMLSelectElement>('select[aria-label="Protocol"]')!, 'soap')
    expect(editable.onUpdateProtocol).toHaveBeenCalledWith('soap')
  })

  it('shows no base URL for a protocol that addresses its own target', () => {
    mount(script('kafka'))
    expect(container.querySelector('[data-author-field="base_url"]')).toBeNull()
  })
})
