// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { loadEngineConfigDefaults, resetEngineConfigDefaultsCache } from './debugEngineDefaults'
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

describe('HttpTransportRuntimeSection proxy mode', () => {
  const select = () => container.querySelector<HTMLSelectElement>('select[aria-label="Proxy mode"]')!
  const choose = (value: string) => act(() => {
    // A browser fires no change event when the shown option is picked again.
    expect(select().value).not.toBe(value)
    Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(select(), value)
    select().dispatchEvent(new Event('change', { bubbles: true }))
  })
  const mountWithDefault = async (http: ScriptDefinition['config']['http'], fleetDefault?: string) => {
    resetEngineConfigDefaultsCache()
    vi.stubGlobal('fetch', vi.fn(async () => new Response(
      JSON.stringify({ config: { base_url: '' }, ...(fleetDefault ? { http_proxy_mode_default: fleetDefault } : {}) }),
      { status: 200, headers: { 'Content-Type': 'application/json' } },
    )))
    let handlers!: ReturnType<typeof mount>
    await act(async () => {
      handlers = mount(script('http', { http }), ['proxy'])
      await loadEngineConfigDefaults()
    })
    return handlers
  }
  afterEach(() => {
    vi.unstubAllGlobals()
    resetEngineConfigDefaultsCache()
  })

  it.each([
    ['system', 'Default (system proxy)'],
    ['none', 'Default (no proxy)'],
    [undefined, 'Default'],
  ])('shows an unset mode as its own option naming the fleet default %s', async (fleetDefault, label) => {
    await mountWithDefault({ keep_alive: true }, fleetDefault)
    expect(select().value).toBe('')
    expect(select().selectedOptions[0].textContent).toBe(label)
    expect(Array.from(select().options).map(option => option.value)).toEqual(['', 'none', 'system', 'pac', 'custom'])
  })

  it('saves an explicit none or system from the unset state in one step', async () => {
    const handlers = await mountWithDefault({ keep_alive: true }, 'system')
    choose('none')
    expect(handlers.onUpdateField).toHaveBeenLastCalledWith('config.http', { keep_alive: true, proxy_mode: 'none' })
    choose('system')
    expect(handlers.onUpdateField).toHaveBeenLastCalledWith('config.http', { keep_alive: true, proxy_mode: 'system' })
  })

  it('shows a mode the engine does not know as its own option that Default clears', async () => {
    const handlers = await mountWithDefault({ keep_alive: true, proxy_mode: 'wpad' }, 'system')
    expect(select().value).toBe('wpad')
    expect(select().selectedOptions[0].textContent).toBe('Unknown (wpad)')
    expect(container.querySelector('[data-unknown-proxy-mode-note]')?.textContent).toContain('uses no proxy')
    choose('')
    expect(Object.keys(handlers.onUpdateField.mock.calls[0][1])).toEqual(['keep_alive'])
  })

  it.each([['NONE', 'none', 'No proxy'], [' System ', 'system', 'System / environment proxy']])('reads the mode %j without regard to case, as the engine does', async (stored, value, label) => {
    await mountWithDefault({ proxy_mode: stored }, 'none')
    expect(select().value).toBe(value)
    expect(select().selectedOptions[0].textContent).toBe(label)
    expect(container.querySelector('[data-unknown-proxy-mode-note]')).toBeNull()
  })

  it('removes the mode when Default is chosen, so the script stays unset', async () => {
    const handlers = await mountWithDefault({ keep_alive: true, proxy_mode: 'none' }, 'system')
    expect(select().value).toBe('none')
    choose('')
    expect(handlers.onUpdateField).toHaveBeenCalledTimes(1)
    expect(Object.keys(handlers.onUpdateField.mock.calls[0][1])).toEqual(['keep_alive'])
  })
})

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

  it('keeps header counts visible with descriptive labels when vertical tab headings hide duplicate text and formats singular error count', () => {
    act(() => root.render(
      <HttpTransportRuntimeSection
        script={{
          ...script('http'),
          config: {
            base_url: 'https://example.test',
            http: { default_headers: { '': 'missing-header-name' } },
          },
        }}
        sectionIsActive={() => true}
        onSelectSection={() => {}}
        onUpdateField={() => {}}
        httpTransportTabs={['request_defaults', 'session_cache']}
        activeHttpTransportTab="request_defaults"
        hidePersistentSummary
      />,
    ))
    const heading = container.querySelector('#http-transport-heading-request_defaults')!
    expect(heading.classList.contains('sr-only')).toBe(false)
    expect(heading.querySelector('.sr-only')?.textContent?.trim()).toBe('HTTP request defaults')
    expect(heading.querySelector('.http-tab-count')?.closest('.sr-only')).toBeNull()
    expect(heading.querySelector('.http-tab-count')?.textContent?.trim()).toBe('1 default header')
    expect(heading.querySelector('.http-tab-error')?.textContent?.trim()).toBe('1 error')
    expect(container.querySelector('.http-settings-persistent-summary')).toBeNull()
  })

  it('keeps proxy and authentication password show/hide toggles outside their labels', () => {
    mount(script('http', {
      http: {
        proxy_mode: 'custom',
        proxy: { url: 'http://proxy.example:8080', password: 'secret' },
        auth: { type: 'basic', username: 'alice', password: 'secret' },
      },
    }), ['proxy', 'authentication'])

    const proxyRow = container.querySelector('[data-catalog-path="config.http.proxy.password"]')!
    const proxyInput = proxyRow.querySelector<HTMLInputElement>('input')!
    const proxyLabel = proxyRow.querySelector<HTMLLabelElement>('label')!
    const proxyToggle = proxyRow.querySelector<HTMLButtonElement>('button')!
    expect(proxyLabel.htmlFor).toBe(proxyInput.id)
    expect(proxyLabel.textContent).toBe('Proxy password')
    expect(proxyToggle.closest('label')).toBeNull()

    const authRow = container.querySelector('[data-catalog-path="config.http.auth.password"]')!
    const authInput = authRow.querySelector<HTMLInputElement>('input')!
    const authLabel = authRow.querySelector<HTMLLabelElement>('label')!
    const authToggle = authRow.querySelector<HTMLButtonElement>('button')!
    expect(authLabel.htmlFor).toBe(authInput.id)
    expect(authToggle.closest('label')).toBeNull()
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
