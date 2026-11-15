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
})
