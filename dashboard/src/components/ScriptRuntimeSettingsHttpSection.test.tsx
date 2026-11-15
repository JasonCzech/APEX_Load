// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { HttpTransportRuntimeSection } from './ScriptRuntimeSettingsHttpSection'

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

function mount(value: ScriptDefinition, tabs: Parameters<typeof HttpTransportRuntimeSection>[0]['httpTransportTabs'] = ['request_defaults']) {
  const handlers = { onUpdateField: vi.fn() }
  act(() => root.render(
    <HttpTransportRuntimeSection script={value} sectionIsActive={section => section === 'http'} onSelectSection={() => {}} httpTransportTabs={tabs} {...handlers} />,
  ))
  return handlers
}

const headings = () => Array.from(container.querySelectorAll('.runtime-group-subsection-heading')).map(heading => heading.firstChild?.textContent?.trim())

describe('HttpTransportRuntimeSection', () => {
  it('shows the Playwright browser panel only to browser scripts', () => {
    mount(script('http'), ['request_defaults', 'browser'])
    expect(container.querySelector('#http-transport-panel-browser')).toBeNull()
    expect(container.querySelector('#http-transport-panel-request-defaults')).toBeTruthy()

    mount(script('browser'), ['browser'])
    expect(container.querySelector('#http-transport-panel-browser')).toBeTruthy()
  })

  it('keeps the persistent HTTP summary out of the live regions, so field edits do not re-announce it', () => {
    mount(script('http'), ['request_defaults'])
    const summary = container.querySelector('.http-settings-persistent-summary')
    expect(summary?.textContent).toContain('Effective HTTP settings')
    expect(summary?.getAttribute('role')).toBeNull()
    expect(summary?.closest('[role="status"], [aria-live]')).toBeNull()
  })

  it('shows the panels a group asks for as headed sub-sections, with no tab row', () => {
    mount(script('http'), ['tls', 'proxy', 'authentication'])
    expect(container.querySelector('[role="tab"]')).toBeNull()
    expect(container.querySelector('.http-transport-mobile-select')).toBeNull()
    expect(headings()).toEqual(['HTTP TLS', 'HTTP proxy', 'HTTP authentication'])
    expect(container.querySelector('#http-transport-panel-tls')?.getAttribute('aria-labelledby')).toBe('http-transport-heading-tls')
    expect(container.querySelector('#http-transport-panel-request-defaults')).toBeNull()

    mount(script('http'), ['session_cache'])
    expect(container.querySelector('#http-transport-panel-session-cache')).toBeTruthy()
    expect(container.querySelector('#http-transport-panel-request-defaults')).toBeNull()
  })

  describe('Playwright browser tab', () => {
    const control = <T extends Element>(path: string, selector: string) => container.querySelector<T>(`[data-catalog-path="${path}"] ${selector}`)
    const setValue = (element: HTMLInputElement | HTMLSelectElement, value: string) => act(() => {
      const prototype = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
      Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
      element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
    })

    it('edits the emulated geolocation, dropping it when every field is emptied', () => {
      const handlers = mount(script('browser', { browser: { engine: 'chromium', geolocation: { latitude: 52.52 } } }), ['browser'])
      expect(control<HTMLInputElement>('config.browser.geolocation.latitude', 'input')?.value).toBe('52.52')
      setValue(control<HTMLInputElement>('config.browser.geolocation.longitude', 'input')!, '13.405')
      expect(handlers.onUpdateField).toHaveBeenLastCalledWith('config.browser', { engine: 'chromium', geolocation: { latitude: 52.52, longitude: 13.405 } })
      setValue(control<HTMLInputElement>('config.browser.geolocation.latitude', 'input')!, '')
      expect(handlers.onUpdateField).toHaveBeenLastCalledWith('config.browser', { engine: 'chromium' })
    })

    it('edits the browser traceparent, EPT calibration and experience canary', () => {
      const handlers = mount(script('browser', { browser: { engine: 'chromium', traceparent: false } }), ['browser'])
      const traceparent = control<HTMLSelectElement>('config.browser.traceparent', 'select')!
      expect(traceparent.value).toBe('false')
      setValue(traceparent, '')
      expect(handlers.onUpdateField).toHaveBeenLastCalledWith('config.browser', { engine: 'chromium' })
      setValue(control<HTMLSelectElement>('config.browser.ept_calibration', 'select')!, 'true')
      expect(handlers.onUpdateField).toHaveBeenLastCalledWith('config.browser', { engine: 'chromium', traceparent: false, ept_calibration: true })
      act(() => control<HTMLInputElement>('config.browser.experience_canary', 'input')!.click())
      expect(handlers.onUpdateField).toHaveBeenLastCalledWith('config.browser', { engine: 'chromium', traceparent: false, experience_canary: true })
    })

    it('summarizes a stored observer session read-only', () => {
      mount(script('browser', { browser: { engine: 'chromium', session: { strategy: 'storage_state_pool', identities: [{ username: 'a', storage_state: '{{secret.A}}' }, { username: 'b', storage_state: '{{secret.B}}' }], start_gap_ms: 2000 } } }), ['browser'])
      const summary = container.querySelector('[data-testid="browser-session-summary"]')!
      expect(summary.textContent).toContain('Storage state pool')
      expect(summary.textContent).toContain('2 identities')
      expect(summary.textContent).toContain('2000 ms (2 s)')
      expect(summary.querySelector('input, select, textarea')).toBeNull()
    })
  })
})
