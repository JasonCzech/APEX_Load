// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { AppiumConfig, ScriptDefinition } from '../types/scripts'
import RuntimeFields from './AppiumRuntimeFields'
import { ipadFreezeCheck, ipadUnopenedAppID, withIPadFreezeCheck } from './appiumIPadModel'
import { appiumAppFileProblem, appiumAppWith, appiumDeviceSummary, appiumEvidenceWith, appiumMetricsOn, appiumMetricsWith, appiumProviderFor, appiumTimingWith } from './appiumRuntimeModel'
import { CanonicalGroupFilterContext } from './runtime-settings/canonicalGroupFilter'
import type { CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'
import { focusRuntimeSettingControl } from './runtime-settings/focusRuntimeSettingControl'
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
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Capabilities must be valid JSON.')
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
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Device cloud options must be valid JSON.')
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
      const video = Array.from(container.querySelectorAll('label')).find(item => /^Record the (device )?screen$/.test(item.textContent || ''))!.querySelector('input')!
      return {
        // Said at the switch itself, not at the segment length that is off until video is on.
        note: container.querySelector(`[id="${video.getAttribute('aria-describedby')}"]`)!,
        segment: container.querySelector<HTMLInputElement>('[data-catalog-path="config.appium.evidence.video_segment_seconds"] input')!,
      }
    }
    const server_url = 'http://127.0.0.1:4723'
    const ipad = await shown({ server_url, capabilities: { platformName: 'iOS' }, provider: { name: 'local' } })
    expect(ipad.segment.placeholder).toBe('60')
    expect(ipad.note.textContent).toContain('iPadOS 18 or newer and a root tunnel')
    expect(ipad.note.textContent).toContain('use synthetic data')
    const link = ipad.note.querySelector('a')!
    expect(link.getAttribute('href')).toBe('#/docs?guide=user-guide&article=scenarios&section=held-ipads')
    expect(link.getAttribute('target')).toBe('_blank')
    const android = await shown({ server_url, capabilities: { platformName: 'Android' } })
    expect(android.segment.placeholder).toBe('120')
    expect(android.note.textContent).toContain('use synthetic data')
    const cloud = await shown({ server_url, capabilities: { platformName: 'iOS' }, provider: { name: 'kobiton' } })
    expect(cloud.segment.placeholder).toBe('120')
    expect(cloud.note.querySelector('a')).toBeNull()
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

const NEW_IPAD: AppiumConfig = { server_url: 'http://127.0.0.1:4723', capabilities: { platformName: 'iOS', 'appium:automationName': 'XCUITest' } }

describe('the iPad setup', () => {
  let container: HTMLDivElement
  let root: Root
  let config: AppiumConfig

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  /** The fields as the editor holds them, in one canonical group or (null) all of them. */
  async function mount(start: AppiumConfig, group: CanonicalRuntimeGroupId | null = null) {
    config = start
    const render = () => root.render(
      <CanonicalGroupFilterContext.Provider value={group}>
        <AppiumRuntimeFields config={config} onChange={next => { config = next; render() }} />
      </CanonicalGroupFilterContext.Provider>,
    )
    await act(async () => render())
  }

  const setup = () => container.querySelector<HTMLElement>('.appium-ipad-setup')!
  const text = (label: string) => {
    const found = Array.from(setup().querySelectorAll('label')).find(item => item.textContent === label)!
    return setup().querySelector<HTMLInputElement>(`[id="${found.htmlFor}"]`)!
  }
  const box = (label: string) => Array.from(container.querySelectorAll('label')).find(item => item.textContent === label)!.querySelector('input')!
  const provider = () => container.querySelector<HTMLSelectElement>('[data-catalog-path="config.appium.provider.name"] select')!
  const raw = () => container.querySelector<HTMLTextAreaElement>('[data-catalog-path="config.appium.capabilities"] textarea')!
  const advanced = () => Array.from(container.querySelectorAll('details'))
  const type = (input: HTMLInputElement | HTMLTextAreaElement, value: string) => act(async () => setValue(input, value))
  const click = (element: HTMLElement) => act(async () => element.click())
  async function choose(select: HTMLSelectElement, value: string) {
    await act(async () => {
      select.value = value
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
  }

  it('comes first, and writes the capabilities and evidence the other fields use', async () => {
    await mount({ ...NEW_IPAD, capabilities: { ...NEW_IPAD.capabilities, 'appium:xcodeOrgId': 'TEAM' } })
    expect(container.querySelector('.appium-ipad-setup, details')).toBe(setup())
    expect(setup().querySelector('[data-catalog-path="config.appium.server_url"]')).not.toBeNull()
    // Everything else waits under a closed Advanced.
    expect(advanced().map(item => item.open)).toEqual([false, false, false])
    expect(advanced().every(item => !item.querySelector('summary')!.hidden)).toBe(true)

    await type(text('iPad UDID'), '{{secret.IPAD_UDID}}')
    await type(text('App bundle ID'), 'com.example.shop')
    await click(box('Keep the app signed in'))
    await click(box('Record the device screen'))
    expect(config.capabilities).toEqual({
      platformName: 'iOS', 'appium:automationName': 'XCUITest', 'appium:xcodeOrgId': 'TEAM',
      'appium:udid': '{{secret.IPAD_UDID}}', 'appium:bundleId': 'com.example.shop', 'appium:noReset': true,
    })
    expect(config.evidence).toEqual({ video: true })
    expect(setup().textContent).toContain('References project secret IPAD_UDID')
    expect(JSON.parse(raw().value)).toEqual(config.capabilities)

    // One video switch when all groups are on screen.
    expect(container.querySelectorAll('[data-catalog-path="config.appium.evidence.video"]')).toHaveLength(0)
    await click(box('Keep the app signed in'))
    await type(text('App bundle ID'), '')
    expect(Object.keys(config.capabilities!)).not.toContain('appium:noReset')
    expect(Object.keys(config.capabilities!)).not.toContain('appium:bundleId')
  })

  it('reads what the raw capabilities and config.appium hold, and writes it where the author did', async () => {
    await mount({ capabilities: { platformName: 'iOS', 'appium:options': { udid: 'OLD', bundleId: 'com.example.old', noReset: 'true', wdaLocalPort: 8200 } }, app: { id: 'com.example.old' } })
    expect([text('iPad UDID').value, text('App bundle ID').value, box('Keep the app signed in').checked]).toEqual(['OLD', 'com.example.old', true])
    await type(text('iPad UDID'), 'NEW')
    await type(text('App bundle ID'), 'com.example.new')
    expect(config.capabilities).toEqual({ platformName: 'iOS', 'appium:options': { udid: 'NEW', bundleId: 'com.example.new', noReset: 'true', wdaLocalPort: 8200 } })
    expect(config.app).toEqual({ id: 'com.example.new' })

    await type(raw(), '{"platformName": "iOS", "appium:udid": "RAW", "appium:bundleId": "com.example.raw"}')
    expect([text('iPad UDID').value, text('App bundle ID').value, box('Keep the app signed in').checked]).toEqual(['RAW', 'com.example.raw', false])
  })

  it('picks the Local provider when a UDID is first entered, and says so', async () => {
    await mount(NEW_IPAD)
    // Local needs a UDID: a bundle id alone leaves the provider.
    await type(text('App bundle ID'), 'com.example.shop')
    expect(config.provider).toBeUndefined()
    await type(text('iPad UDID'), '{{secret.IPAD_UDID}}')
    expect(config.provider).toEqual({ name: 'local' })
    expect(setup().querySelector('[role="status"]')!.textContent).toContain('Device provider set to Local')

    // The author's choice stays, also while the UDID is edited.
    await choose(provider(), '')
    expect(setup().querySelector('[role="status"]')!.textContent).toBe('')
    await type(text('iPad UDID'), 'OTHER')
    expect(config.provider).toBeUndefined()
    // Clearing and entering it again must not replace the picked Generic.
    await type(text('iPad UDID'), '')
    await type(text('iPad UDID'), 'AGAIN')
    expect(config.provider).toBeUndefined()
  })

  it.each([
    { name: 'generic', provider: 'generic' },
    { name: 'a device cloud', provider: 'kobiton' },
  ])('leaves a provider written as $name', async ({ provider: name }) => {
    await mount({ ...NEW_IPAD, provider: { name } })
    await type(text('iPad UDID'), 'ABC')
    expect(config.provider).toEqual({ name })
  })

  it('says what a missing or unusable UDID means', async () => {
    await mount({ ...NEW_IPAD, provider: { name: 'local' } })
    expect(setup().textContent).toContain('The Local provider needs it')
    expect(text('iPad UDID').getAttribute('aria-invalid')).toBe('true')
    await type(text('iPad UDID'), 'auto')
    expect(setup().textContent).toContain('auto can open a simulator')

    await act(async () => root.unmount())
    root = createRoot(container)
    await mount({ ...NEW_IPAD, devices: [{ udid: '{{secret.IPAD_1}}' }] })
    expect(text('iPad UDID').disabled).toBe(true)
    expect(setup().textContent).toContain('This script has a device list')
    expect(advanced()[0].querySelector('summary')!.textContent).toContain('Set here: Devices.')

    await act(async () => root.unmount())
    root = createRoot(container)
    await mount({ ...NEW_IPAD, provider: { name: 'browserstack' } })
    expect(text('iPad UDID').disabled).toBe(true)
    expect(setup().textContent).toContain('BrowserStack chooses a device by its name')
  })

  it('warns when the session would remove the app and its sign-in', async () => {
    await mount({ ...NEW_IPAD, app: { ref: '/builds/shop.ipa' } })
    expect(setup().textContent).toContain('can remove the installed app and its sign-in')
    await click(box('Keep the app signed in'))
    expect(setup().textContent).not.toContain('can remove the installed app and its sign-in')
    // Keeping the sign-in keeps the old build too, and it must still say so.
    expect(setup().textContent).toContain('the new build is not installed')
  })

  it('says what an iPad does not measure or keep', async () => {
    await mount(NEW_IPAD)
    expect(container.textContent).toContain('On an iPad: battery level only')
    expect(container.textContent).not.toContain('need adb shell')
    const log = box('Keep the device log')
    expect(log.disabled).toBe(true)
    expect(container.querySelector(`[id="${log.getAttribute('aria-describedby')}"]`)!.textContent)
      .toBe('Android only; on an iPad APEX reads the log only to say why the app stopped.')

    // One that is on can still be turned off.
    await act(async () => root.unmount())
    root = createRoot(container)
    await mount({ ...NEW_IPAD, evidence: { device_log: true } })
    expect(box('Keep the device log').disabled).toBe(false)
    await click(box('Keep the device log'))
    expect(config.evidence).toBeUndefined()
  })

  it('detects a frozen app by writing the setting, and clears it again', async () => {
    await mount(NEW_IPAD)
    const freeze = () => box('Detect a frozen app')
    expect(freeze().checked).toBe(false)
    await click(freeze())
    expect(config.capabilities).toEqual({ ...NEW_IPAD.capabilities, 'appium:settings[accessibilityDeadline]': 5 })
    expect(freeze().checked).toBe(true)
    expect(advanced()[2].querySelector('summary')!.textContent).toContain('Frozen app check')
    await click(freeze())
    expect(config.capabilities).toEqual(NEW_IPAD.capabilities)
    expect(container.textContent).toContain('compare only runs with the same setting')
  })

  it('keeps what the author wrote about the freeze check and the other settings', async () => {
    // A limit that works stays as written; only the box's own removal takes it away.
    const written = { ...NEW_IPAD.capabilities, 'appium:settings': { accessibilityDeadline: 8, snapshotMaxDepth: 60 } }
    await mount({ ...NEW_IPAD, capabilities: written })
    expect(box('Detect a frozen app').checked).toBe(true)
    expect(container.textContent).toContain('This script sets 8 seconds')
    await click(box('Detect a frozen app'))
    expect(config.capabilities).toEqual({ ...NEW_IPAD.capabilities, 'appium:settings': { snapshotMaxDepth: 60 } })

    // One that leaves the check off is said so and replaced where it is; the
    // bracket form counts over the map.
    expect(withIPadFreezeCheck({ capabilities: { 'appium:settings': { accessibilityDeadline: 5 }, 'settings[accessibilityDeadline]': '3' } }, true).capabilities)
      .toEqual({ 'appium:settings': { accessibilityDeadline: 5 }, 'settings[accessibilityDeadline]': 5 })
    expect(ipadFreezeCheck({ capabilities: { 'appium:settings[accessibilityDeadline]': 3 } })).toMatchObject({ on: false, ignored: true })
    expect(ipadFreezeCheck({ capabilities: { 'appium:settings[accessibilityDeadline]': 0 } })).toMatchObject({ on: false, ignored: false })
    expect(ipadFreezeCheck({ capabilities: { 'settings': { accessibilityDeadline: ' 600 ' } } }).on).toBe(true)
    expect(withIPadFreezeCheck({ capabilities: { settings: { accessibilityDeadline: 5 }, 'settings[accessibilityDeadline]': 5 } }, false).capabilities).toEqual({})
  })

  it('offers no freeze check where APEX has none', async () => {
    await mount({ ...NEW_IPAD, provider: { name: 'kobiton' } })
    expect(container.textContent).not.toContain('Detect a frozen app')
    await act(async () => root.unmount())
    root = createRoot(container)
    await mount({ capabilities: { platformName: 'Android' } })
    expect(container.textContent).not.toContain('Detect a frozen app')
  })

  it('leaves an Android script as it was', async () => {
    await mount({ capabilities: { platformName: 'Android', 'appium:automationName': 'UiAutomator2' } })
    expect(container.querySelector('.appium-ipad-setup')).toBeNull()
    expect(advanced().every(item => item.open && item.querySelector('summary')!.hidden)).toBe(true)
    expect(box('Keep the device log').disabled).toBe(false)
    expect(container.textContent).toContain('need adb shell')
    expect(container.querySelectorAll('[data-catalog-path="config.appium.evidence.video"]')).toHaveLength(1)
  })

  it('keeps the capabilities field in place and open while the platform is typed to iOS', async () => {
    await mount({ capabilities: { platformName: 'Android' } }, 'protocol_behavior_session')
    const field = raw()
    await act(async () => field.focus())
    await type(field, '{"platformName": "iOS"}')
    expect(raw()).toBe(field)
    expect(document.activeElement).toBe(field)
    expect(field.closest('details')!.open).toBe(true)
  })

  it('keeps an unfinished Capabilities draft while the other fields stay usable or wait', async () => {
    await mount({ ...NEW_IPAD, evidence: { video: true } })
    await type(raw(), '{"platformName": "iOS",')
    expect(container.querySelector('[role="alert"]')!.textContent).toContain('Capabilities must be valid JSON.')
    expect(container.querySelector('[role="alert"]')!.textContent).toContain('The last valid version is still in use.')
    expect(advanced()[2].querySelector('summary')!.textContent).toContain('Capabilities (JSON) has an error.')
    // Every field that writes the capabilities waits, so none can replace the draft.
    for (const field of [text('iPad UDID'), text('App bundle ID'), box('Keep the app signed in'), text('Apple team ID'), box('Detect a frozen app'), box('Let Xcode register this iPad (first start only)')]) {
      expect(field.disabled).toBe(true)
    }
    await click(box('Record the device screen'))
    expect(raw().value).toBe('{"platformName": "iOS",')
    await type(raw(), '{"platformName": "iOS"}')
    expect(text('iPad UDID').disabled).toBe(false)
    expect(advanced()[2].querySelector('summary')!.textContent).not.toContain('has an error')
  })

  it('sends a jump to Capabilities to the JSON, not to a field that writes there', async () => {
    for (const group of [null, 'protocol_behavior_session'] as const) {
      await mount(NEW_IPAD, group)
      await act(async () => { focusRuntimeSettingControl(container, ['config.appium.capabilities']) })
      expect(document.activeElement).toBe(raw())
      await act(async () => root.unmount())
      root = createRoot(container)
    }
  })

  it('shows only the bundle id that is sent, and offers an App ID that opens nothing', async () => {
    await mount({ capabilities: { platformName: 'iOS' }, app: { id: 'com.example.b' } })
    expect(text('App bundle ID').value).toBe('')
    expect(setup().querySelector('[data-unopened-app]')!.textContent).toContain('The App ID com.example.b does not open the app by itself.')
    await click(setup().querySelector<HTMLButtonElement>('[data-unopened-app] button')!)
    expect(config.capabilities).toEqual({ platformName: 'iOS', 'appium:bundleId': 'com.example.b' })
    expect(config.app).toEqual({ id: 'com.example.b' })
    expect(text('App bundle ID').value).toBe('com.example.b')
    expect(setup().querySelector('[data-unopened-app]')).toBeNull()

    // The keyboard goes on in the field, and the change is said.
    expect(document.activeElement).toBe(text('App bundle ID'))
    expect(setup().querySelector('[data-app-id-used]')!.textContent).toBe('App bundle ID set to com.example.b.')

    // Clearing the field, at once or letter by letter, undoes the button only.
    for (const step of [[''], ['com.example', 'c', '']]) {
      for (const value of step) await type(text('App bundle ID'), value)
      expect(config).toEqual({ capabilities: { platformName: 'iOS' }, app: { id: 'com.example.b' } })
      await click(setup().querySelector<HTMLButtonElement>('[data-unopened-app] button')!)
    }

    // Another App ID stays as it is.
    await type(text('App bundle ID'), 'com.example.a')
    await type(raw(), '{"platformName": "iOS", "appium:bundleId": "com.example.c"}')
    await type(text('App bundle ID'), '')
    expect(text('App bundle ID').value).toBe('')
    expect(config.app).toEqual({ id: 'com.example.a' })
  })

  it('lets an App ID that followed the bundle ID follow what is typed after clearing it', async () => {
    const both = (id: string) => ({ capabilities: { platformName: 'iOS', 'appium:bundleId': id }, app: { id } })
    await mount(both('com.example.shopp'))
    await act(async () => text('App bundle ID').focus())
    await type(text('App bundle ID'), '')
    expect(config.app).toEqual({ id: 'com.example.shopp' })
    for (const value of ['c', 'com.example.shop']) await type(text('App bundle ID'), value)
    expect(config).toEqual(both('com.example.shop'))

    // Also one that the button filled in.
    await type(text('App bundle ID'), '')
    await act(async () => text('App bundle ID').blur())
    await click(setup().querySelector<HTMLButtonElement>('[data-unopened-app] button')!)
    await type(text('App bundle ID'), '')
    await type(text('App bundle ID'), 'com.example.new')
    expect(config).toEqual(both('com.example.new'))
  })

  it('leaves an App ID that names another app when the bundle ID is cleared and typed again', async () => {
    await mount({ capabilities: { platformName: 'iOS', 'appium:bundleId': 'com.example.a' }, app: { id: 'com.example.b' } })
    await act(async () => text('App bundle ID').focus())
    for (const value of ['', 'com.example.c']) await type(text('App bundle ID'), value)
    expect(config).toEqual({ capabilities: { platformName: 'iOS', 'appium:bundleId': 'com.example.c' }, app: { id: 'com.example.b' } })
  })

  it('leaves an App ID that names another app when the bundle ID typed passes through it', async () => {
    await mount({ capabilities: { platformName: 'iOS' }, app: { id: 'com.example.shop' } })
    await act(async () => text('App bundle ID').focus())
    for (const value of ['com.example.sho', 'com.example.shop', 'com.example.shop.', 'com.example.shop.beta']) await type(text('App bundle ID'), value)
    expect(config).toEqual({ capabilities: { platformName: 'iOS', 'appium:bundleId': 'com.example.shop.beta' }, app: { id: 'com.example.shop' } })
    // Back over it, to another build.
    for (const value of ['com.example.shop', 'com.example.shop.uat']) await type(text('App bundle ID'), value)
    expect(config.app).toEqual({ id: 'com.example.shop' })
  })

  it('knows what else opens an app', () => {
    const app = { id: 'com.example.shop' }
    expect(ipadUnopenedAppID({ capabilities: { platformName: 'iOS' }, app })).toBe('com.example.shop')
    expect(ipadUnopenedAppID({ capabilities: { platformName: 'iOS', 'kobiton:app': 'kobiton-store:v123' }, app })).toBe('')
    expect(ipadUnopenedAppID({ capabilities: { platformName: 'iOS' }, app: { ...app, ref: '/builds/shop.ipa' } })).toBe('')
    expect(ipadUnopenedAppID({ capabilities: { 'appium:options': { app: '/builds/shop.ipa' } }, app })).toBe('')
    expect(ipadUnopenedAppID({ capabilities: { browserName: 'Safari' }, app })).toBe('')
    expect(ipadUnopenedAppID({ capabilities: { platformName: 'iOS' } })).toBe('')
  })

  it('says beside the switches how long the files are kept', async () => {
    await mount(NEW_IPAD)
    expect(setup().textContent).toContain('deleted some time after the run: 7 days, unless')
    await act(async () => root.unmount())
    root = createRoot(container)
    await mount({ capabilities: { platformName: 'Android' } })
    for (const name of ['Record the device screen', 'Keep the device log']) {
      expect(document.getElementById(box(name).getAttribute('aria-describedby')!)!.textContent).toContain('Device evidence retention days')
    }
  })

  it('says that the session start timeout also gives the helper app time, on an own iPad only', async () => {
    await mount(NEW_IPAD)
    const field = () => container.querySelector('[data-catalog-path="config.appium.session_timeout_ms"]')!
    expect(field().textContent).toContain('appium:wdaLaunchTimeout')
    for (const other of [{ ...NEW_IPAD, provider: { name: 'kobiton' } }, { capabilities: { platformName: 'Android' } }]) {
      await act(async () => root.unmount())
      root = createRoot(container)
      await mount(other)
      expect(field().textContent).not.toContain('appium:wdaLaunchTimeout')
    }
  })

  it('has fields for signing, and fills the identity a team ID needs', async () => {
    await mount(NEW_IPAD)
    await type(text('Apple team ID'), 'ABCDE12345')
    await type(text('WebDriverAgent bundle ID'), 'com.example.wda')
    await type(text('WebDriverAgent build folder'), '/Users/me/wda')
    await click(box('Let Xcode register this iPad (first start only)'))
    expect(config.capabilities).toEqual({
      ...NEW_IPAD.capabilities, 'appium:xcodeOrgId': 'ABCDE12345', 'appium:xcodeSigningId': 'Apple Development',
      'appium:updatedWDABundleId': 'com.example.wda', 'appium:derivedDataPath': '/Users/me/wda', 'appium:allowProvisioningDeviceRegistration': true,
    })
    await type(text('Signing identity'), '')
    expect(setup().textContent).toContain('A team ID counts only together with a signing identity.')
    await type(text('Signing identity'), 'Apple Distribution')
    await type(text('Apple team ID'), '')
    expect(config.capabilities!['appium:xcodeSigningId']).toBe('Apple Distribution')

    await act(async () => root.unmount())
    root = createRoot(container)
    await mount({ ...NEW_IPAD, provider: { name: 'kobiton' } })
    expect(setup().textContent).not.toContain('Apple team ID')
  })

  it('says how to find the bundle id and where secrets are kept', async () => {
    await mount(NEW_IPAD)
    expect(setup().textContent).toContain('xcrun devicectl device info apps')
    expect(setup().querySelector('a[href*="shared-assets"]')).not.toBeNull()
  })

  it('says what Generic means for an iPad whose UDID is already entered', async () => {
    await mount({ ...NEW_IPAD, capabilities: { ...NEW_IPAD.capabilities, 'appium:udid': 'ABC' } })
    expect(setup().textContent).toContain('This script uses Generic')
    expect(setup().textContent).not.toContain('APEX sets Local when you enter the UDID')
  })

  it('names a field by its label alone, with the hint as its description', async () => {
    await mount({ ...NEW_IPAD, capabilities: { ...NEW_IPAD.capabilities } })
    for (const [path, control, name] of [
      ['server_url', 'input', 'Appium server URL'], ['provider.name', 'select', 'Device provider'], ['timing.settle', 'select', 'Step timing'],
      ['metrics.enabled', 'select', 'Device metrics'], ['capabilities', 'textarea', 'Capabilities (JSON)'], ['evidence.video_segment_seconds', 'input', 'Video segment length (s)'],
    ]) {
      const field = container.querySelector(`[data-catalog-path="config.appium.${path}"] ${control}`)!
      expect(container.querySelector(`[id="${field.getAttribute('aria-labelledby')}"]`)!.textContent).toBe(name)
    }
  })

  it('says a freeze setting does nothing on a device cloud', async () => {
    await mount({ ...NEW_IPAD, provider: { name: 'kobiton' }, capabilities: { ...NEW_IPAD.capabilities, 'appium:settings[accessibilityDeadline]': 5 } })
    expect(container.textContent).toContain('does not check for a frozen app on a device cloud')
  })

  it('opens Advanced for a settings search or a link that focuses a field in it', async () => {
    await mount(NEW_IPAD, 'protocol_behavior_session')
    // The video switch stands beside its segment length here, for a search to find.
    expect(container.querySelector('[data-catalog-path="config.appium.evidence.video"]')).not.toBeNull()
    const box = advanced()[0]
    expect(box.open).toBe(false)
    await act(async () => { focusRuntimeSettingControl(container, ['config.appium.timing.probe']) })
    expect(box.open).toBe(true)
    expect((document.activeElement as HTMLElement).closest('[data-catalog-path="config.appium.timing.probe"]')).not.toBeNull()
  })
})
