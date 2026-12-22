// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { AppiumConfig } from '../types/scripts'
import AppiumRuntimeFields from './AppiumRuntimeFields'
import { appiumDeviceSummary, appiumEvidenceWith, appiumMetricsOn, appiumMetricsWith, appiumProviderFor, appiumTimingWith } from './appiumRuntimeModel'
import { requiresScriptBaseURL } from './scriptAuthoringAssist'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function setValue(element: HTMLInputElement | HTMLTextAreaElement, value: string) {
  const prototype = element instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype
  Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
  element.dispatchEvent(new Event('input', { bubbles: true }))
}

describe('AppiumRuntimeFields', () => {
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

  it('edits the server and commits capabilities only when they parse to an object', async () => {
    let config: AppiumConfig = { server_url: 'http://127.0.0.1:4723', capabilities: { platformName: 'iOS' } }
    const onChange = vi.fn((next: AppiumConfig) => { config = next })
    const render = () => root.render(<AppiumRuntimeFields config={config} onChange={onChange} />)
    await act(async () => render())

    const server = container.querySelector('input') as HTMLInputElement
    await act(async () => setValue(server, 'https://{{secret.CLOUD_USER}}:{{secret.CLOUD_KEY}}@hub.example.com/wd/hub'))
    expect(onChange).toHaveBeenLastCalledWith(expect.objectContaining({ server_url: 'https://{{secret.CLOUD_USER}}:{{secret.CLOUD_KEY}}@hub.example.com/wd/hub' }))
    await act(async () => render())

    const capabilities = container.querySelector('textarea') as HTMLTextAreaElement
    const calls = onChange.mock.calls.length
    await act(async () => setValue(capabilities, '{"platformName": "iOS",'))
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('Capabilities must be valid JSON.')
    await act(async () => setValue(capabilities, '["iOS"]'))
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('Capabilities must be a JSON object.')
    expect(onChange).toHaveBeenCalledTimes(calls)

    await act(async () => setValue(capabilities, '{"platformName": "iOS", "appium:deviceName": "iPad Air"}'))
    expect(container.querySelector('[role="alert"]')).toBeNull()
    expect(config.capabilities).toEqual({ platformName: 'iOS', 'appium:deviceName': 'iPad Air' })
    expect(config.server_url).toContain('hub.example.com')
  })

  it('takes capabilities changed elsewhere, replacing a draft that does not parse', async () => {
    const onChange = vi.fn()
    await act(async () => root.render(<AppiumRuntimeFields config={{ capabilities: { platformName: 'iOS' } }} onChange={onChange} />))
    const capabilities = container.querySelector('textarea') as HTMLTextAreaElement
    await act(async () => setValue(capabilities, '{"platformName":'))
    expect(container.querySelector('[role="alert"]')).not.toBeNull()
    await act(async () => root.render(<AppiumRuntimeFields config={{ capabilities: { platformName: 'Android' } }} onChange={onChange} />))
    expect(JSON.parse((container.querySelector('textarea') as HTMLTextAreaElement).value)).toEqual({ platformName: 'Android' })
    expect(container.querySelector('[role="alert"]')).toBeNull()
  })

  it('sets a device cloud and its options, and drops them with the cloud', async () => {
    let config: AppiumConfig = { server_url: 'https://{{secret.U}}:{{secret.K}}@hub-cloud.browserstack.com/wd/hub', capabilities: { platformName: 'Android' } }
    const onChange = vi.fn((next: AppiumConfig) => { config = next })
    const render = () => act(async () => root.render(<AppiumRuntimeFields config={config} onChange={onChange} />))
    const options = () => container.querySelector('[data-catalog-path="config.appium.provider.options"] textarea') as HTMLTextAreaElement | null
    const choose = async (name: string) => {
      const select = container.querySelector('[data-catalog-path="config.appium.provider.name"] select') as HTMLSelectElement
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(select, name)
        select.dispatchEvent(new Event('change', { bubbles: true }))
      })
      await render()
    }
    await render()
    expect(options()).toBeNull()
    await choose('browserstack')
    expect(container.textContent).toContain('hub-cloud.browserstack.com')
    expect(container.textContent).toContain('not yet run against a live account')
    await act(async () => setValue(options()!, '{"device": '))
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('Device cloud options must be valid JSON.')
    await act(async () => setValue(options()!, '{"device": "Samsung Galaxy S24"}'))
    await render()
    expect(config.provider).toEqual({ name: 'browserstack', options: { device: 'Samsung Galaxy S24' } })
    expect(appiumDeviceSummary(config)).toContain('Samsung Galaxy S24')
    // Another cloud keeps the options it also takes; coming back finds the rest.
    await act(async () => setValue(options()!, '{"device": "Samsung Galaxy S24", "project": "Shop"}'))
    await render()
    await choose('kobiton')
    expect(container.textContent).toContain('device_group')
    expect(config.provider).toEqual({ name: 'kobiton', options: { device: 'Samsung Galaxy S24' } })
    await choose('')
    expect(config.provider).toBeUndefined()
    expect(options()).toBeNull()
    await choose('browserstack')
    expect(config.provider).toEqual({ name: 'browserstack', options: { device: 'Samsung Galaxy S24', project: 'Shop' } })
    await act(async () => setValue(options()!, '{}'))
    await render()
    expect(config.provider).toEqual({ name: 'browserstack' })
    // Cleared options stay cleared.
    await choose('')
    await choose('browserstack')
    expect(config.provider).toEqual({ name: 'browserstack' })
  })

  it('picks the device provider, leaving the default out of the script', async () => {
    let config: AppiumConfig = { server_url: 'http://127.0.0.1:4723', capabilities: { platformName: 'Android' } }
    const onChange = vi.fn((next: AppiumConfig) => { config = next })
    const render = () => root.render(<AppiumRuntimeFields config={config} onChange={onChange} />)
    await act(async () => render())
    const select = container.querySelector('[data-catalog-path="config.appium.provider.name"] select') as HTMLSelectElement
    expect(select.value).toBe('')
    await act(async () => {
      select.value = 'local'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(config.provider).toEqual({ name: 'local' })
    await act(async () => render())
    await act(async () => {
      select.value = ''
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(config.provider).toBeUndefined()
    expect(appiumProviderFor('local')).toEqual({ name: 'local' })
  })

  it('edits step timing, leaving every default out of the script', async () => {
    let config: AppiumConfig = { server_url: 'http://127.0.0.1:4723', capabilities: { platformName: 'Android' } }
    const onChange = vi.fn((next: AppiumConfig) => { config = next })
    const render = () => root.render(<AppiumRuntimeFields config={config} onChange={onChange} />)
    await act(async () => render())
    const settle = container.querySelector('[data-catalog-path="config.appium.timing.settle"] select') as HTMLSelectElement
    expect(settle.value).toBe('')
    await act(async () => {
      settle.value = 'none'
      settle.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(config.timing).toEqual({ settle: 'none' })
    await act(async () => render())
    const hub = container.querySelector('[data-catalog-path="config.appium.timing.hub_correction"] input') as HTMLInputElement
    expect(hub.checked).toBe(true)
    await act(async () => { hub.click() })
    expect(config.timing).toEqual({ settle: 'none', hub_correction: false })
    await act(async () => render())
    const probe = container.querySelector('[data-catalog-path="config.appium.timing.probe"] select') as HTMLSelectElement
    await act(async () => {
      probe.value = 'screenshot'
      probe.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(config.timing).toEqual({ settle: 'none', hub_correction: false, probe: 'screenshot' })
    await act(async () => render())
    // Back to every default: no timing block at all.
    await act(async () => {
      settle.value = ''
      settle.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => render())
    await act(async () => { hub.click() })
    await act(async () => render())
    await act(async () => {
      probe.value = ''
      probe.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(config.timing).toBeUndefined()
    expect(appiumTimingWith({ settle: 'auto', probe: 'source', hub_correction: true, stable_ms: 500 }, {})).toBeUndefined()
    expect(appiumTimingWith(undefined, { stable_ms: 800 })).toEqual({ stable_ms: 800 })
  })

  it('edits device metrics, following the provider until the script turns them on or off', async () => {
    let config: AppiumConfig = { server_url: 'http://127.0.0.1:4723', capabilities: { platformName: 'Android' }, provider: { name: 'local' } }
    const onChange = vi.fn((next: AppiumConfig) => { config = next })
    const render = () => root.render(<AppiumRuntimeFields config={config} onChange={onChange} />)
    await act(async () => render())
    const enabled = container.querySelector('[data-catalog-path="config.appium.metrics.enabled"] select') as HTMLSelectElement
    expect(enabled.value).toBe('')
    expect(enabled.options[0].textContent).toContain('Provider default (on')
    await act(async () => {
      enabled.value = 'off'
      enabled.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(config.metrics).toEqual({ enabled: false })
    await act(async () => render())
    const interval = container.querySelector('[data-catalog-path="config.appium.metrics.interval_ms"] input') as HTMLInputElement
    expect(interval.disabled).toBe(true)
    await act(async () => {
      enabled.value = ''
      enabled.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(config.metrics).toBeUndefined()
    expect(appiumMetricsOn({})).toBe(false)
    expect(appiumMetricsOn({ provider: { name: ' Local ' } })).toBe(true)
    expect(appiumMetricsOn({ provider: { name: 'generic' }, metrics: { enabled: true } })).toBe(true)
    expect(appiumMetricsWith({ interval_ms: 5000 }, {})).toBeUndefined()
    expect(appiumMetricsWith(undefined, { interval_ms: 2000 })).toEqual({ interval_ms: 2000 })
  })

  it('edits crash evidence, leaving the default (relaunch on) out of the script', async () => {
    let config: AppiumConfig = { server_url: 'http://127.0.0.1:4723', capabilities: { platformName: 'Android' } }
    const onChange = vi.fn((next: AppiumConfig) => { config = next })
    const render = () => root.render(<AppiumRuntimeFields config={config} onChange={onChange} />)
    await act(async () => render())
    // Keeping the whole device log returns with its storage (MP4.3).
    expect(container.querySelector('[data-catalog-path="config.appium.evidence.logs"]')).toBeNull()
    const relaunch = container.querySelector('[data-catalog-path="config.appium.evidence.relaunch_after_crash"] input') as HTMLInputElement
    expect(relaunch.checked).toBe(true)
    await act(async () => { relaunch.click() })
    expect(config.evidence).toEqual({ relaunch_after_crash: false })
    await act(async () => render())
    await act(async () => { relaunch.click() })
    expect(config.evidence).toBeUndefined()
    expect(appiumEvidenceWith({ relaunch_after_crash: true }, {})).toBeUndefined()
  })

  it('edits device video and the pixel opt-in, keeping only what is on', async () => {
    let config: AppiumConfig = { server_url: 'http://127.0.0.1:4723', capabilities: { platformName: 'Android' } }
    const onChange = vi.fn((next: AppiumConfig) => { config = next })
    const render = () => root.render(<AppiumRuntimeFields config={config} onChange={onChange} />)
    await act(async () => render())
    const video = () => container.querySelector('[data-catalog-path="config.appium.evidence.video"] input') as HTMLInputElement
    const segment = () => container.querySelector('[data-catalog-path="config.appium.evidence.video_segment_seconds"] input') as HTMLInputElement
    const keep = () => container.querySelector('[data-catalog-path="config.appium.evidence.keep_pixels_after_sensitive_input"] input') as HTMLInputElement
    expect(video().checked).toBe(false)
    expect(segment().disabled).toBe(true)
    expect(keep().checked).toBe(false)
    await act(async () => { video().click() })
    expect(config.evidence).toEqual({ video: true })
    await act(async () => render())
    expect(segment().disabled).toBe(false)
    expect(segment().max).toBe('170')
    await act(async () => { keep().click() })
    expect(config.evidence).toEqual({ video: true, keep_pixels_after_sensitive_input: true })
    await act(async () => render())
    await act(async () => { video().click() })
    expect(config.evidence).toEqual({ keep_pixels_after_sensitive_input: true })
    expect(appiumEvidenceWith({ video: true, video_segment_seconds: 60 }, { video: undefined, video_segment_seconds: undefined })).toBeUndefined()
    expect(appiumEvidenceWith(undefined, { video: true, video_segment_seconds: 30 })).toEqual({ video: true, video_segment_seconds: 30 })
  })

  it('edits the device log switch, keeping it only when on', async () => {
    let config: AppiumConfig = { server_url: 'http://127.0.0.1:4723', capabilities: { platformName: 'Android' } }
    const onChange = vi.fn((next: AppiumConfig) => { config = next })
    const render = () => root.render(<AppiumRuntimeFields config={config} onChange={onChange} />)
    await act(async () => render())
    const log = () => container.querySelector('[data-catalog-path="config.appium.evidence.device_log"] input') as HTMLInputElement
    expect(log().checked).toBe(false)
    await act(async () => { log().click() })
    expect(config.evidence).toEqual({ device_log: true })
    await act(async () => render())
    expect(log().checked).toBe(true)
    await act(async () => { log().click() })
    expect(config.evidence).toBeUndefined()
    expect(appiumEvidenceWith({ device_log: false }, {})).toBeUndefined()
  })

  it('accepts a stable window as long as the element wait (a settle always has the window plus a second)', async () => {
    await act(async () => root.render(<AppiumRuntimeFields config={{ element_timeout_ms: 2000, timing: { stable_ms: 2000 } }} onChange={() => {}} />))
    expect(container.querySelector('[data-catalog-path="config.appium.timing.stable_ms"] [role="alert"]')).toBeNull()
  })

  it('reads a provider name in any case, as the server does', async () => {
    await act(async () => root.render(<AppiumRuntimeFields config={{ provider: { name: ' Local ' } }} onChange={vi.fn()} />))
    const select = container.querySelector('[data-catalog-path="config.appium.provider.name"] select') as HTMLSelectElement
    expect(select.value).toBe('local')
    expect(select.selectedOptions[0].textContent).toBe('Local lab device or emulator')
  })

  it('shows a provider this dashboard does not offer as unsupported', async () => {
    await act(async () => root.render(<AppiumRuntimeFields config={{ provider: { name: 'devicefarm' } }} onChange={vi.fn()} />))
    const select = container.querySelector('[data-catalog-path="config.appium.provider.name"] select') as HTMLSelectElement
    expect(select.value).toBe('devicefarm')
    expect(select.selectedOptions[0].textContent).toBe('devicefarm (not supported)')
  })

  it('does not need a base URL', () => {
    expect(requiresScriptBaseURL('appium')).toBe(false)
  })

  it('names the device and the server', () => {
    expect(appiumDeviceSummary({
      server_url: 'https://user:key@hub.example.com/wd/hub',
      capabilities: { platformName: 'iOS', 'appium:deviceName': 'iPad Air' },
    })).toBe('iOS · iPad Air · hub.example.com')
    expect(appiumDeviceSummary(undefined)).toBe('server pending')
  })
})
