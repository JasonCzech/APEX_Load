// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import RuntimeSettingsGroupEditor, { type RuntimeEditorGroup } from './RuntimeSettingsGroupEditor'
import { findInRuntimeGroups, openRuntimeView } from './runtimeTabs/groupEditorTestNavigation'
import { type ScenarioRuntimeSettingsDraft } from '../types'
import { buildRuntimeSettingsPayload } from './scenarioPayloadUtils'

// A browser group's own settings in the scenario editor: the Playwright
// context's locale, access and diagnostics, and the new-user cache rows the
// browser adapter reads.

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root
let latest: ScenarioRuntimeSettingsDraft | undefined

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
  latest = undefined
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

const BROWSER_GROUP: RuntimeEditorGroup = { name: 'Storefront', scriptId: 's1', protocol: 'browser', scriptConfig: { base_url: 'https://shop.example.test', browser: { engine: 'chromium', locale: 'en-US' } } }
const HTTP_GROUP: RuntimeEditorGroup = { name: 'Checkout', scriptId: 's2', protocol: 'http', scriptConfig: { base_url: 'https://shop.example.test' } }

function Harness({ group }: { group: RuntimeEditorGroup }) {
  const [draft, setDraft] = useState<ScenarioRuntimeSettingsDraft | undefined>(undefined)
  return (
    <RuntimeSettingsGroupEditor
      groups={[group]}
      focusedIndex={0}
      onFocusChange={() => {}}
      overrides={[draft]}
      onChange={(_, next) => {
        latest = next
        setDraft(next)
      }}
      onApplyToGroups={() => {}}
    />
  )
}

function mount(group: RuntimeEditorGroup) {
  act(() => root.render(<Harness group={group} />))
}

const payload = () => (latest ? buildRuntimeSettingsPayload(latest) : undefined)

function fieldFor(path: string): HTMLElement | null {
  return findInRuntimeGroups(container, () => container.querySelector<HTMLElement>(`.runtime-override-field[data-override-path="${path}"]`))
}

function setValue(element: HTMLInputElement | HTMLSelectElement, value: string) {
  const prototype = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
  act(() => {
    Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
    element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
  })
}

describe('scenario editor browser group settings', () => {
  it('offers clear-cache-for-a-new-user beside the new-user toggle on a browser group', () => {
    mount(BROWSER_GROUP)
    const field = fieldFor('browser_emulation.cache.clear_cache_for_new_user')
    expect(field).not.toBeNull()
    setValue(field!.querySelector('select')!, 'false')
    expect(payload()?.browser_emulation).toEqual({ cache: { clear_cache_for_new_user: false } })
    expect(payload()?.override_fields).toEqual(['browser_emulation.cache.clear_cache_for_new_user'])
  })

  it('keeps one clear-cache control on an HTTP group, the Browser emulation one', () => {
    mount(HTTP_GROUP)
    openRuntimeView(container, 'protocol_behavior_session')
    expect(container.querySelectorAll('[data-override-path="browser_emulation.cache.clear_cache_for_new_user"]').length).toBe(1)
    expect(container.querySelector('[data-http-subtab-panel="session_cache"] [data-override-path="browser_emulation.cache.clear_cache_for_new_user"]')).toBeNull()
  })

  it('overrides the browser locale and proxy server under browser_config, each with its own reset', () => {
    mount(BROWSER_GROUP)
    const locale = fieldFor('browser.locale')!
    expect(locale.querySelector('input')!.placeholder).toContain('en-US')
    setValue(locale.querySelector('input')!, 'de-DE')
    setValue(fieldFor('browser.proxy.server')!.querySelector('input')!, 'http://proxy.example.test:3128')
    expect(payload()?.browser_config).toEqual({ locale: 'de-DE', proxy: { server: 'http://proxy.example.test:3128' } })
    expect(payload()?.override_fields).toEqual(['browser.locale', 'browser.proxy.server'])
    expect(payload()?.http).toBeUndefined()
    expect(payload()?.browser_emulation).toBeUndefined()

    const resetLocale = fieldFor('browser.locale')!.querySelector<HTMLButtonElement>('.runtime-override-reset')!
    act(() => resetLocale.click())
    expect(payload()?.browser_config).toEqual({ proxy: { server: 'http://proxy.example.test:3128' } })
    expect(payload()?.override_fields).toEqual(['browser.proxy.server'])
    const resetProxy = fieldFor('browser.proxy.server')!.querySelector<HTMLButtonElement>('.runtime-override-reset')!
    act(() => resetProxy.click())
    expect(payload()).toBeUndefined()
  })

  it('offers the HAR, diagnostics and browser credential fields, and names what stays on the script', () => {
    mount(BROWSER_GROUP)
    for (const path of ['browser.timezone', 'browser.storage_state', 'browser.http_credentials.username', 'browser.http_credentials.password', 'browser.proxy.password', 'browser.har_capture', 'browser.har_sla_threshold_ms', 'browser.traceparent', 'browser.experience_canary', 'browser.ept_calibration']) {
      expect([path, fieldFor(path) !== null]).toEqual([path, true])
    }
    setValue(fieldFor('browser.har_capture')!.querySelector('select')!, 'on_sla_breach')
    setValue(fieldFor('browser.har_sla_threshold_ms')!.querySelector('input')!, '2500')
    expect(payload()?.browser_config).toEqual({ har_capture: 'on_sla_breach', har_sla_threshold_ms: 2500 })
    expect(fieldFor('browser.http_credentials.password')!.querySelector('input')!.type).toBe('password')
    openRuntimeView(container, 'security_proxy_auth')
    expect(container.querySelector('[data-testid="browser-script-only-note-security_proxy_auth"]')?.textContent).toBe('Browser client certificates and observer sessions are edited on the script.')
    openRuntimeView(container, 'target_identity')
    expect(container.querySelector('[data-testid="browser-script-only-note-target_identity"]')?.textContent).toBe('Browser geolocation is edited on the script.')
  })

  it('shows no browser fields on an HTTP group', () => {
    mount(HTTP_GROUP)
    expect(fieldFor('browser.locale')).toBeNull()
    expect(fieldFor('browser.proxy.server')).toBeNull()
  })
})

describe('scenario editor Summary for a browser group', () => {
  it('lists no HTTP transport row for a browser group, though the scenario defaults set HTTP proxy, TLS and a timeout', () => {
    const scenarioDefault = { http: { proxy_mode: 'custom', tls: { min_version: '1.2' }, request_timeout_ms: 45000 }, override_fields: ['http.proxy_mode', 'http.tls.min_version', 'http.request_timeout_ms'] }
    const render = (group: RuntimeEditorGroup) => act(() => root.render(
      <RuntimeSettingsGroupEditor
        groups={[group]}
        focusedIndex={0}
        onFocusChange={() => {}}
        overrides={[undefined]}
        scenarioDefault={scenarioDefault as never}
        onChange={() => {}}
        onApplyToGroups={() => {}}
      />,
    ))
    const summaryLabels = () => Array.from(container.querySelectorAll('.runtime-override-row > td:first-child')).map(cell => cell.textContent)

    render(BROWSER_GROUP)
    openRuntimeView(container, 'summary')
    expect(summaryLabels()).not.toContain('HTTP transport')
    expect(container.textContent).not.toContain('45000 ms (45 s) timeout')

    render(HTTP_GROUP)
    openRuntimeView(container, 'summary')
    expect(summaryLabels()).toContain('HTTP transport')
  })
})
