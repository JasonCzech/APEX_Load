// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { changeValue, createTabHarness, overrideTabContext } from './overrideTabTestHarness'
import HttpTransportOverrideTab, { type HttpTransportOverrideTabProps } from './HttpTransportOverrideTab'

const harness = createTabHarness()
beforeEach(() => harness.setup())
afterEach(() => harness.teardown())
const control = (path: string, selector = 'input, select') => harness.container.querySelector<HTMLInputElement & HTMLSelectElement>(`[data-override-path="${path}"] ${selector}`)!

const SUB_TABS: HttpTransportOverrideTabProps['subTabs'] = ['request_defaults', 'session_cache', 'browser_emulation']

function mount(ctx: HttpTransportOverrideTabProps['ctx'], props: Partial<HttpTransportOverrideTabProps> = {}) {
  harness.render(
    <HttpTransportOverrideTab
      ctx={ctx}
      subTabs={SUB_TABS}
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
      originLabelFor={() => "Script default"}
      {...props}
    />,
  )
}

describe('HttpTransportOverrideTab', () => {
  it('shows each panel its group asks for as a headed sub-section, the browser one only for browser groups', () => {
    mount(overrideTabContext().ctx)
    const panels = () => Array.from(harness.container.querySelectorAll('[data-http-subtab-panel]')).map(panel => panel.getAttribute('data-http-subtab-panel'))
    const headings = () => Array.from(harness.container.querySelectorAll('[data-http-subtab-panel] > .runtime-group-subsection-heading')).map(heading => heading.firstChild?.textContent)
    expect(harness.container.querySelector('[role="tab"]')).toBeNull()
    expect(panels()).toEqual(['request_defaults', 'session_cache'])
    expect(headings()).toEqual(['HTTP request defaults', 'HTTP session and cache'])
    mount(overrideTabContext().ctx, { browserApplicable: true })
    expect(panels()).toEqual(['request_defaults', 'session_cache', 'browser_emulation'])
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
