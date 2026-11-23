// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { BrowserEmulationRuntimeSection } from './ScriptRuntimeSettingsBrowserEmulationSection'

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

vi.mock('../hooks/api/useSystemApi', () => ({
  useSystemApi: () => ({ getBrowserEmulationCatalog: () => Promise.reject(new Error('offline')) }),
}))

describe('BrowserEmulationRuntimeSection', () => {
  it('switches to a custom User-Agent, clearing the specific browser', () => {
    const onUpdateField = vi.fn()
    act(() => root.render(
      <BrowserEmulationRuntimeSection
        script={script('http', { browser_emulation: { mode: 'specific', browser_type: 'chrome', language: 'de-DE' } })}
        sectionIsActive={section => section === 'browser_emulation'}
        onSelectSection={() => {}}
        onUpdateField={onUpdateField}
        onSelectHTTPTransportTab={() => {}}
      />,
    ))
    const custom = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="radio"]')).find(input => input.checked === false)!
    act(() => custom.click())
    expect(onUpdateField).toHaveBeenCalledWith('config.browser_emulation', expect.objectContaining({ mode: 'custom', browser_type: undefined, language: 'de-DE' }))
  })

  it('reads and writes clear cache for a new user as Default, Enabled or Disabled', () => {
    const onUpdateField = vi.fn()
    act(() => root.render(
      <BrowserEmulationRuntimeSection
        script={script('http', { browser_emulation: { cache: { clear_cache_for_new_user: false, simulate_prefetch: true } } })}
        sectionIsActive={section => section === 'browser_emulation'}
        onSelectSection={() => {}}
        onUpdateField={onUpdateField}
        onSelectHTTPTransportTab={() => {}}
      />,
    ))
    const select = container.querySelector<HTMLSelectElement>('[data-catalog-path="config.browser_emulation.cache.clear_cache_for_new_user"] select')!
    expect(select.value).toBe('false')
    expect(select.selectedOptions[0].textContent).toBe('Disabled')
    const choose = (value: string) => act(() => {
      Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(select, value)
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    choose('')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.browser_emulation', { cache: { simulate_prefetch: true } })
    expect(Object.keys(onUpdateField.mock.lastCall![1].cache)).not.toContain('clear_cache_for_new_user')
    choose('true')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.browser_emulation', { cache: { simulate_prefetch: true, clear_cache_for_new_user: true } })
    const sessionCacheLink = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Open Session & cache')!
    expect(sessionCacheLink.classList.contains('link-button')).toBe(true)
    expect(sessionCacheLink.classList.contains('runtime-override-action-link')).toBe(true)
  })
})
