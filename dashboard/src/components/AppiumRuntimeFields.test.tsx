// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { AppiumConfig, ScriptDefinition } from '../types/scripts'
import RuntimeFields from './AppiumRuntimeFields'
import { appiumAppFileProblem, appiumAppWith, appiumDeviceSummary, appiumEvidenceWith, appiumMetricsOn, appiumMetricsWith, appiumProviderFor, appiumTimingWith } from './appiumRuntimeModel'
import { requiresScriptBaseURL } from './scriptAuthoringAssist'
import { useAppiumAppUpload } from './useAppiumAppUpload'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const { uploadDeviceApp } = vi.hoisted(() => ({ uploadDeviceApp: vi.fn() }))
vi.mock('../hooks/api/useScriptApi', () => ({ useScriptApi: () => ({ uploadDeviceApp }) }))

// AppiumRuntimeFields with the upload its editor holds.
function AppiumRuntimeFields({ config, projectId, onChange }: { config?: AppiumConfig; projectId?: string; onChange: (config: AppiumConfig) => void }) {
  const script: ScriptDefinition = { name: 'Shop', protocol: 'appium', version: '1', config: { base_url: '', appium: config }, actions: [] }
  const appUpload = useAppiumAppUpload({
    scope: 0, projectId, readScript: () => script, blockedBy: () => '', onError: () => {},
    onEdit: edit => onChange(edit(script).config.appium!),
  })
  return <RuntimeFields config={config} appUpload={appUpload} onChange={onChange} />
}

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

  it('edits the device list with the provider\'s fields, and leaves the key out without devices', async () => {
    let config: AppiumConfig = { provider: { name: 'local' } }
    const render = () => root.render(<AppiumRuntimeFields config={config} onChange={next => { config = next; render() }} />)
    await act(async () => render())
    const list = () => container.querySelector('[data-catalog-path="config.appium.devices"]')!
    const button = (name: string) => Array.from(list().querySelectorAll('button')).find(item => (item.getAttribute('aria-label') ?? item.textContent) === name)!
    await act(async () => button('Add device').click())
    await act(async () => setValue(list().querySelector('[aria-label="Device 1 UDID"]') as HTMLInputElement, 'emulator-5554'))
    expect(config.devices).toEqual([{ udid: 'emulator-5554' }])
    expect(list().querySelector('[aria-label="Device 1 Device group"]')).toBeNull()
    expect(appiumDeviceSummary(config)).toContain('1 device')
    // The rules see the script's own capabilities.
    config = { ...config, capabilities: { 'appium:deviceName': 'Pixel 8' } }
    await act(async () => render())
    expect(list().querySelector('.device-list-problems')?.textContent).toContain('Capability deviceName names one device')
    await act(async () => button('Remove Device 1').click())
    expect('devices' in config).toBe(false)
  })

  it('names the app by reference and identity, leaving the block out when it is empty', async () => {
    let config: AppiumConfig = { provider: { name: 'local' } }
    const render = () => root.render(<AppiumRuntimeFields config={config} onChange={next => { config = next; render() }} />)
    await act(async () => render())
    const field = (name: string) => container.querySelector(`[data-catalog-path="config.appium.app.${name}"] input`) as HTMLInputElement

    await act(async () => setValue(field('ref'), '/builds/shop.apk'))
    await act(async () => setValue(field('id'), 'com.example.shop'))
    await act(async () => setValue(field('version'), '4.2.0'))
    await act(async () => setValue(field('build'), '120'))
    expect(config.app).toEqual({ ref: '/builds/shop.apk', id: 'com.example.shop', version: '4.2.0', build: '120' })
    // A local Appium server reads its own path: nothing to upload.
    expect(container.querySelector('input[type="file"]')).toBeNull()

    for (const name of ['ref', 'id', 'version', 'build']) await act(async () => setValue(field(name), ''))
    expect(config).toEqual({ provider: { name: 'local' }, app: undefined })
  })

  it('uploads an app file for a device cloud and keeps edits made meanwhile', async () => {
    let config: AppiumConfig = { provider: { name: 'browserstack' }, app: { ref: 'bs://old' } }
    const render = () => root.render(<AppiumRuntimeFields config={config} projectId="proj-1" onChange={next => { config = next; render() }} />)
    await act(async () => render())
    const pick = async (file: File) => {
      const input = container.querySelector('input[type="file"]') as HTMLInputElement
      Object.defineProperty(input, 'files', { configurable: true, value: [file] })
      await act(async () => { input.dispatchEvent(new Event('change', { bubbles: true })) })
    }

    uploadDeviceApp.mockReset()
    await pick(new File(['x'], 'shop.zip'))
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('Choose an Android .apk or an iOS .ipa file.')
    expect(uploadDeviceApp).not.toHaveBeenCalled()

    uploadDeviceApp.mockRejectedValueOnce(new Error('uploaded app exceeds the size limit'))
    await pick(new File(['x'], 'shop.apk'))
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('uploaded app exceeds the size limit')
    expect(config.app).toEqual({ ref: 'bs://old' })

    let answer: (upload: unknown) => void = () => {}
    uploadDeviceApp.mockImplementationOnce(() => new Promise(resolve => { answer = resolve }))
    await pick(new File(['x'], 'shop.apk'))
    const version = container.querySelector('[data-catalog-path="config.appium.app.version"] input') as HTMLInputElement
    await act(async () => setValue(version, '4.2.0'))
    await act(async () => answer({ import_id: 'device-app', file_name: 'shop.apk', storage_ref: 'file:///assets/shop.apk', sha256: 'ab', size_bytes: 1, uploaded_at: '2026-12-22T10:00:00Z' }))
    expect(uploadDeviceApp).toHaveBeenLastCalledWith(expect.any(File), { project_id: 'proj-1' })
    expect(config.app).toEqual({ version: '4.2.0', file: { file_name: 'shop.apk', storage_ref: 'file:///assets/shop.apk', sha256: 'ab', size_bytes: 1 } })

    const reference = container.querySelector('[data-catalog-path="config.appium.app.ref"] input') as HTMLInputElement
    expect(reference.disabled).toBe(true)
    await act(async () => { (Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Remove file') as HTMLButtonElement).click() })
    // The version was the removed file's: the next file starts without it.
    expect(config.app).toBeUndefined()
  })

  it.each(['4.2.0', '4.1.0'])('keeps version %s typed after the old file was removed during the upload', async typed => {
    let config: AppiumConfig = { provider: { name: 'browserstack' }, app: { version: '4.1.0', build: '7', file: { file_name: 'old.apk', storage_ref: 'file:///assets/old.apk', sha256: 'aa', size_bytes: 1 } } }
    const render = () => root.render(<AppiumRuntimeFields config={config} projectId="proj-1" onChange={next => { config = next; render() }} />)
    await act(async () => render())
    let answer: (upload: unknown) => void = () => {}
    uploadDeviceApp.mockImplementationOnce(() => new Promise(resolve => { answer = resolve }))
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    Object.defineProperty(input, 'files', { configurable: true, value: [new File(['x'], 'shop.apk')] })
    await act(async () => { input.dispatchEvent(new Event('change', { bubbles: true })) })
    await act(async () => { (Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Remove file') as HTMLButtonElement).click() })
    expect(config.app).toBeUndefined()
    await act(async () => setValue(container.querySelector('[data-catalog-path="config.appium.app.version"] input') as HTMLInputElement, typed))
    const file = { file_name: 'shop.apk', storage_ref: 'file:///assets/shop.apk', sha256: 'ab', size_bytes: 1 }
    await act(async () => answer(file))
    expect(config.app).toEqual({ version: typed, file })
  })

  it('lets a reference and a file replace each other, and checks a picked file', () => {
    const file = { file_name: 'shop.ipa', storage_ref: 'file:///a', sha256: 'ab', size_bytes: 1 }
    // A file that replaces an app takes the old version and build with it.
    expect(appiumAppWith({ ref: 'bs://1', id: 'com.example.shop', version: '4.1.0', build: '7' }, { file })).toEqual({ file, id: 'com.example.shop' })
    expect(appiumAppWith({ file, version: '4.1.0', build: '7' }, { file: { ...file, sha256: 'cd' } })).toEqual({ file: { ...file, sha256: 'cd' } })
    // Also when its reference was cleared by hand first, which alone keeps them.
    const cleared = appiumAppWith({ ref: 'bs://1', version: '4.1.0', build: '7' }, { ref: '' })
    expect(cleared).toEqual({ version: '4.1.0', build: '7' })
    expect(appiumAppWith(cleared, { file })).toEqual({ file })
    expect(appiumAppWith({ file, version: '4.1.0' }, { file: { ...file } })).toEqual({ file, version: '4.1.0' })
    expect(appiumAppWith({ file }, { ref: 'bs://2' })).toEqual({ ref: 'bs://2' })
    // So does a file that is removed.
    expect(appiumAppWith({ file, id: 'com.example.shop', version: '4.1.0', build: '7' }, { file: undefined })).toEqual({ id: 'com.example.shop' })
    expect(appiumAppFileProblem({ name: 'Shop.IPA', size: 10 })).toBe('')
    expect(appiumAppFileProblem({ name: 'shop.apk', size: 0 })).toBe('The file is empty.')
    expect(appiumAppFileProblem({ name: 'shop.apk', size: 257 * 1024 * 1024 })).toBe('The file is larger than 256 MB.')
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

  it('says what video of an iPad needs, and its shorter default segment', async () => {
    const shown = async (config: AppiumConfig) => {
      await act(async () => root.render(<AppiumRuntimeFields config={config} onChange={() => {}} />))
      return container.querySelector('[data-catalog-path="config.appium.evidence.video_segment_seconds"]') as HTMLElement
    }
    const server_url = 'http://127.0.0.1:4723'
    const field = await shown({ server_url, capabilities: { platformName: 'iOS' }, provider: { name: 'local' } })
    expect(field.querySelector('input')!.placeholder).toBe('60')
    expect(field.textContent).toContain('iPadOS 18 or newer and a root tunnel')
    expect(field.textContent).toContain('use synthetic data')
    expect((await shown({ server_url, capabilities: { platformName: 'Android' } })).querySelector('input')!.placeholder).toBe('120')
    expect((await shown({ server_url, capabilities: { platformName: 'iOS' }, provider: { name: 'kobiton' } })).querySelector('input')!.placeholder).toBe('120')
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
    expect(select.selectedOptions[0].textContent).toBe('Local lab device, emulator or simulator')
    // What is true of iPads: tried on a simulated one, and it needs its udid.
    expect(select.closest('label')?.textContent).toContain('For an iPad, write its udid: iOS is checked on a simulated iPad only, never on a real one.')
    expect(container.querySelector('[data-catalog-path="config.appium.capabilities"]')?.textContent).toContain('For an iPad: iOS, XCUITest, its appium:udid')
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
