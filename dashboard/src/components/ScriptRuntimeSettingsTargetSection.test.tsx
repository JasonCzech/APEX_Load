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

  it('offers a stored script with the unrunnable https protocol a change to HTTP', () => {
    const handlers = mount(script('https', { base_url: 'https://api.example.test' }, { actions: [{ type: 'http_get', name: 'Home', target: '/' }] }))
    const notice = container.querySelector('[data-testid="legacy-protocol-notice"]')!
    expect(notice.textContent).toContain('not a runnable protocol')
    act(() => {
      notice.querySelector('button')!.click()
    })
    expect(handlers.onUpdateProtocol).toHaveBeenCalledWith('http')

    mount(script('http', { base_url: 'https://api.example.test' }))
    expect(container.querySelector('[data-testid="legacy-protocol-notice"]')).toBeNull()
  })

  it('shows no base URL for a protocol that addresses its own target', () => {
    mount(script('kafka'))
    expect(container.querySelector('[data-author-field="base_url"]')).toBeNull()
  })

  it('opens with the base URL, protocol and version, and folds native services until the script declares one', () => {
    mount(script('http', { base_url: 'https://api.example.test' }))
    const baseUrl = container.querySelector('[data-author-field="base_url"]')!
    const services = container.querySelector('[aria-label="Native script services"]')!
    // The target fields come before the native services in document order.
    expect(baseUrl.compareDocumentPosition(services) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(container.querySelector('[aria-label="Protocol"]')!.compareDocumentPosition(services) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    const disclosure = container.querySelector<HTMLDetailsElement>('[data-testid="native-services-disclosure"]')!
    expect(disclosure.open).toBe(false)
    expect(disclosure.querySelector('summary')?.textContent).toBe('Native script services None declared')

    act(() => root.unmount())
    root = createRoot(container)
    mount(script('http', { native_services: { live_tables: [{ alias: 'work', operations: ['lease'] }] } }))
    const declared = container.querySelector<HTMLDetailsElement>('[data-testid="native-services-disclosure"]')!
    expect(declared.open).toBe(true)
    expect(declared.querySelector('summary')?.textContent).toBe('Native script services 1 live-table declaration')
  })

  it('shows imported JMeter metadata and sampler schedules as read-only values', () => {
    mount(script('kafka', {
      jmeter: { profile: 'jmeter-5', source_plan_id: 'plan-1', source_group_id: 'tg-orders', timezone: 'Europe/Berlin' },
      sampler_schedules: [{ id: 'orders-rate', segments: [{ start_rps: 5, end_rps: 20, duration_seconds: 60 }, { start_rps: 20, end_rps: 20, duration_seconds: 30 }] }],
    }))
    const metadata = container.querySelector('[data-testid="readonly-schedule-metadata"]')!
    expect(metadata.textContent).toContain('Source timezone')
    expect(metadata.textContent).toContain('Europe/Berlin')
    expect(metadata.textContent).toContain('tg-orders')
    expect(metadata.textContent).toContain('orders-rate')
    expect(metadata.textContent).toContain('2 segments, 1 min 30 s, 5–20 requests/s')
    expect(metadata.querySelector('input, select, textarea, button')).toBeNull()
  })

  it('shows no metadata list for a script without imported JMeter settings', () => {
    mount(script('http'))
    expect(container.querySelector('[data-testid="readonly-schedule-metadata"]')).toBeNull()
  })
})

