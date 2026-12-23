// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import type { AppiumDevice } from '../types/scripts'
import DeviceListEditor, { type DeviceListEditorProps } from './DeviceListEditor'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('DeviceListEditor', () => {
  let container: HTMLDivElement
  let root: Root
  let devices: AppiumDevice[]

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  const render = (initial: AppiumDevice[], props: Partial<DeviceListEditorProps> = {}) => {
    devices = initial
    const draw = () => root.render(<DeviceListEditor devices={devices} onChange={next => { devices = next; draw() }} {...props} />)
    act(draw)
  }
  const field = (label: string) => container.querySelector<HTMLInputElement>(`[aria-label="${label}"]`)
  const click = (name: string) => act(() => {
    const button = Array.from(container.querySelectorAll('button')).find(item => (item.getAttribute('aria-label') ?? item.textContent) === name)
    if (!button) throw new Error(`no button ${name}`)
    button.click()
  })
  const type = (label: string, value: string) => act(() => {
    const input = field(label)!
    const prototype = input instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
    Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(input, value)
    input.dispatchEvent(new Event(input instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
  })

  it('gives an iPad beside each Android example', () => {
    render([{}], { provider: 'local' })
    expect(['Name', 'OS version', 'UDID'].map(label => field(`Device 1 ${label}`)?.placeholder)).toEqual(['Galaxy S24 or iPad Air', '14 or 26.1', 'emulator-5554 or {{secret.IPAD_UDID}}'])
  })

  it('adds, edits, moves and removes devices', () => {
    render([])
    click('Add device')
    click('Add device')
    type('Device 1 Name', 'Pixel 8')
    type('Device 2 OS version', '14')
    expect(devices).toEqual([{ name: 'Pixel 8' }, { platform_version: '14' }])
    click('Move Device 2 up')
    expect(devices).toEqual([{ platform_version: '14' }, { name: 'Pixel 8' }])
    click('Move Device 1 down')
    expect(devices).toEqual([{ name: 'Pixel 8' }, { platform_version: '14' }])
    // A cleared field leaves the entry, as an empty one would be sent.
    type('Device 2 OS version', '')
    expect(devices[1]).toEqual({})
    expect(container.querySelector('.device-list-problems')?.textContent).toContain('Device 2 names no device')
    click('Remove Device 2')
    expect(devices).toEqual([{ name: 'Pixel 8' }])
    expect(container.querySelector('.device-list-problems')).toBeNull()
  })

  it('shows only the fields the provider accepts, and one that is set so it can be cleared', () => {
    render([{ name: 'Pixel 8' }], { provider: 'browserstack' })
    expect(field('Device 1 UDID')).toBeNull()
    expect(field('Device 1 Device group')).toBeNull()
    render([{ udid: 'emulator-5554' }], { provider: 'browserstack' })
    expect(field('Device 1 UDID')).not.toBeNull()
    expect(container.querySelector('.device-list-problems')?.textContent).toContain('the browserstack provider cannot choose a device by UDID')
    render([{ name: 'Pixel 8' }], { provider: 'kobiton' })
    type('Device 1 Device group', 'ORGANIZATION')
    expect(devices).toEqual([{ name: 'Pixel 8', group: 'ORGANIZATION' }])
  })

  it('keeps a masked udid as the server sent it, until it is replaced', () => {
    render([{ udid: '[REDACTED:a1b2c3]', platform_version: '14' }, { name: 'Pixel 8' }])
    expect(field('Device 1 UDID')).toMatchObject({ value: 'device a1b2c3 (kept)', readOnly: true })
    expect(container.innerHTML).not.toContain('REDACTED')
    type('Device 1 OS version', '15')
    click('Move Device 1 down')
    expect(devices).toEqual([{ name: 'Pixel 8' }, { udid: '[REDACTED:a1b2c3]', platform_version: '15' }])
    click('Replace Device 2 UDID')
    expect(devices[1]).toEqual({ platform_version: '15' })
    type('Device 2 UDID', 'emulator-5556')
    expect(devices[1]).toEqual({ platform_version: '15', udid: 'emulator-5556' })
  })

  it('stops at twenty devices', () => {
    render(Array.from({ length: 20 }, (_, index) => ({ name: `Phone ${index}` })))
    expect(Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Add device')?.disabled).toBe(true)
  })
  const focused = () => document.activeElement?.getAttribute('aria-label') ?? document.activeElement?.textContent
  const status = () => container.querySelector('[role="status"]')?.textContent
  const clickFocused = (name: string) => {
    const button = Array.from(container.querySelectorAll('button')).find(item => (item.getAttribute('aria-label') ?? item.textContent) === name)
    act(() => button?.focus())
    click(name)
  }

  it('keeps focus on the device that moved, and says where it is now', () => {
    render([{ name: 'Pixel 8' }, { name: 'Pixel 7' }, { udid: 'R5CT20ABCDE' }, { udid: '[REDACTED:a1b2c3]', name: '[REDACTED:d4e5f6]' }])
    clickFocused('Move Device 3 up')
    expect(focused()).toBe('Move Device 2 up')
    expect(status()).toBe('Device 3 is now device 2 of 4.')
    // At the top it cannot move up again, so focus takes its other move button.
    clickFocused('Move Device 2 up')
    expect(focused()).toBe('Move Device 1 down')
    clickFocused('Move Device 2 down')
    expect(focused()).toBe('Move Device 3 down')
    expect(status()).toBe('Pixel 8 is now device 3 of 4.')
    clickFocused('Move Device 3 down')
    expect(focused()).toBe('Move Device 4 up')
    clickFocused('Move Device 3 up')
    expect(status()).toBe('Device 3 is now device 2 of 4.')
    expect(status()).not.toMatch(/R5CT|a1b2c3|REDACTED/)
  })

  it('keeps focus in the list when a device is added or removed', () => {
    render([])
    clickFocused('Add device')
    expect(focused()).toBe('Device 1 Name')
    render([{ name: 'Pixel 8' }, { name: 'Pixel 7' }, { name: 'Galaxy S24' }])
    clickFocused('Remove Device 1')
    expect(focused()).toBe('Device 1 Name')
    expect(field('Device 1 Name')?.value).toBe('Pixel 7')
    clickFocused('Remove Device 2')
    expect(focused()).toBe('Device 1 Name')
    expect(status()).toBe('Device 2 removed. 1 left.')
    clickFocused('Remove Device 1')
    expect(focused()).toBe('Add device')
  })

  it('moves focus to the input Replace opens, and can keep the masked device after all', () => {
    render([{ udid: '[REDACTED:a1b2c3]' }])
    clickFocused('Replace Device 1 UDID')
    expect(focused()).toBe('Device 1 UDID')
    expect(field('Device 1 UDID')).toMatchObject({ value: '', readOnly: false })
    type('Device 1 UDID', 'emulator-5556')
    clickFocused('Keep device a1b2c3 as Device 1 UDID')
    expect(devices).toEqual([{ udid: '[REDACTED:a1b2c3]' }])
    expect(focused()).toBe('Device 1 UDID')
    // The offer belongs to the row it came from.
    click('Replace Device 1 UDID')
    click('Add device')
    expect(container.textContent).not.toContain('Keep device')
  })

  it('offers to clear a masked field the provider does not take, and keeps focus in the row', () => {
    render([{ name: 'Pixel 8', udid: '[REDACTED:a1b2c3]' }], { provider: 'browserstack' })
    clickFocused('Clear Device 1 UDID')
    expect(devices).toEqual([{ name: 'Pixel 8' }])
    expect(focused()).toBe('Device 1 Name')
    expect(container.textContent).not.toContain('Keep device')
    render([{ name: 'Pixel 8', udid: 'x' }], { provider: 'browserstack' })
    act(() => field('Device 1 UDID')!.focus())
    type('Device 1 UDID', '')
    expect(focused()).toBe('Device 1 Name')
  })

  it('ties each problem to its field, without interrupting for a row just added', () => {
    render([{ name: 'Pixel 8' }, { udid: 'auto' }])
    const describedBy = (label: string) => (field(label)?.getAttribute('aria-describedby') ?? '').split(' ').filter(Boolean).map(id => document.getElementById(id)?.textContent)
    expect(field('Device 2 UDID')?.getAttribute('aria-invalid')).toBe('true')
    expect(describedBy('Device 2 UDID')).toEqual([expect.stringContaining('auto names no device')])
    expect(describedBy('Device 2 Name')).toEqual([])
    expect(field('Device 1 Name')?.hasAttribute('aria-invalid')).toBe(false)
    click('Add device')
    expect(container.querySelector('[role="alert"]')).toBeNull()
    expect(describedBy('Device 3 Name')).toEqual([expect.stringContaining('Device 3 names no device')])
    expect(field('Device 3 Name')?.hasAttribute('aria-invalid')).toBe(false)
  })
})
