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

function mount(value: ScriptDefinition, activeTab: Parameters<typeof HttpTransportRuntimeSection>[0]['activeHTTPTransportTab'] = 'request_defaults') {
  const handlers = { onUpdateField: vi.fn(), onSelectHTTPTransportTab: vi.fn() }
  act(() => root.render(
    <HttpTransportRuntimeSection script={value} sectionIsActive={section => section === 'http'} onSelectSection={() => {}} activeHTTPTransportTab={activeTab} {...handlers} />,
  ))
  return handlers
}

describe('HttpTransportRuntimeSection', () => {
  it('offers the Playwright browser sub-tab only to browser scripts and reports the sub-tab picked', () => {
    const handlers = mount(script('http'))
    expect(container.querySelector('#http-transport-tab-browser')).toBeNull()
    act(() => container.querySelector<HTMLButtonElement>('#http-transport-tab-tls')!.click())
    expect(handlers.onSelectHTTPTransportTab).toHaveBeenCalledWith('tls')

    mount(script('browser'))
    expect(container.querySelector('#http-transport-tab-browser')).toBeTruthy()
  })

  it('shows the panel of the active sub-tab', () => {
    mount(script('http'), 'session_cache')
    expect(container.querySelector('#http-transport-panel-session-cache')).toBeTruthy()
    expect(container.querySelector('#http-transport-panel-request-defaults')).toBeNull()
  })
})
