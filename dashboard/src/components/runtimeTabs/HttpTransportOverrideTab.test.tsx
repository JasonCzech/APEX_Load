// @vitest-environment jsdom
import { act } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { changeValue, createTabHarness, overrideTabContext } from './overrideTabTestHarness'
import HttpTransportOverrideTab, { type HttpTransportOverrideTabProps } from './HttpTransportOverrideTab'

const harness = createTabHarness()
beforeEach(() => harness.setup())
afterEach(() => harness.teardown())
const control = (path: string, selector = 'input, select') => harness.container.querySelector<HTMLInputElement & HTMLSelectElement>(`[data-override-path="${path}"] ${selector}`)!

const SUB_TABS: HttpTransportOverrideTabProps['subTabs'] = [
  { id: 'request_defaults', label: 'Request Defaults' },
  { id: 'session_cache', label: 'Session & Cache' },
  { id: 'tls', label: 'TLS / SSL' },
]

function mount(ctx: HttpTransportOverrideTabProps['ctx'], props: Partial<HttpTransportOverrideTabProps> = {}) {
  const onSelectSubTab = vi.fn()
  harness.render(
    <HttpTransportOverrideTab
      ctx={ctx}
      subTab="session_cache"
      subTabs={SUB_TABS}
      onSelectSubTab={onSelectSubTab}
      protocol="http"
      browserApplicable={false}
      effectiveHttp={{}}
      inheritedHttp={{}}
      effectiveSoap={{}}
      inheritedSoap={{}}
      effectiveBrowser={{}}
      inheritedBrowser={{}}
      effectiveBrowserEmulation={{}}
      inheritedBrowserEmulation={{}}
      effectiveWebRuntime={{}}
      httpSettingsValue={{}}
      httpOriginLabel="Script default"
      webOriginLabel="Script default"
      layerLabel="Group override"
      {...props}
    />,
  )
  return onSelectSubTab
}

describe('HttpTransportOverrideTab', () => {
  it('lists the visible sub-tabs and reports the one picked', () => {
    const onSelectSubTab = mount(overrideTabContext().ctx)
    const tabs = Array.from(harness.container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(tabs.map(tab => tab.querySelector('span')?.textContent)).toEqual(['Request Defaults', 'Session & Cache', 'TLS / SSL'])
    act(() => tabs[2].click())
    expect(onSelectSubTab).toHaveBeenCalledWith('tls')
  })

  it('writes the cache toggle to both switches once browser emulation sets simulate_cache', () => {
    const layer = overrideTabContext()
    mount(layer.ctx, { effectiveBrowserEmulation: { cache: { simulate_cache: true } }, inheritedBrowserEmulation: { cache: { simulate_cache: true } } })
    changeValue(control('http.cache_enabled', 'select'), 'false')
    const next = layer.lastCommit()!
    expect(next.override_fields).toEqual(expect.arrayContaining(['http.cache_enabled', 'browser_emulation.cache.simulate_cache']))
    expect(next.browser_emulation?.cache?.simulate_cache).toBe(false)
  })
})
