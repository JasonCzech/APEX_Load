import { describe, expect, it } from 'vitest'

import { deviceFieldsForProvider, deviceListProblems, describeDevice, describeDeviceList, keptDeviceText, maskedDeviceTag } from './deviceListModel'

const UDID = 'R5CT20ABCDE'

describe('deviceListModel', () => {
  it('offers the fields each provider can choose a device by, and all of them for an unknown one', () => {
    expect(deviceFieldsForProvider(undefined)).toEqual(['name', 'platform_version', 'udid'])
    expect(deviceFieldsForProvider(' Local ')).toEqual(['name', 'platform_version', 'udid'])
    expect(deviceFieldsForProvider('browserstack')).toEqual(['name', 'platform_version'])
    expect(deviceFieldsForProvider('kobiton')).toEqual(['name', 'platform_version', 'udid', 'group'])
    expect(deviceFieldsForProvider('any')).toEqual(['name', 'platform_version', 'udid', 'group'])
  })

  it('describes a device without its udid', () => {
    expect(describeDevice({ name: 'Galaxy S24', platform_version: '14', udid: UDID })).toBe('Galaxy S24, OS 14, udid set')
    expect(describeDevice({ udid: '[REDACTED:a1b2c3]' })).toBe('device a1b2c3 (kept)')
    expect(describeDevice({ udid: '{{secret.PHONE}}' })).toBe('{{secret.PHONE}}')
    expect(describeDevice({ udid: `{{secret.PHONE}}${UDID}` })).toBe('udid set')
    expect(describeDevice({ udid: `[REDACTED:a1b2c3] ${UDID}` })).toBe('udid set')
    expect(describeDevice({})).toBe('not set')
    expect(describeDeviceList([{ name: 'Pixel 8' }, { udid: UDID }])).toBe('1. Pixel 8; 2. udid set')
    expect(describeDeviceList([])).toBe('No device list')
    expect(maskedDeviceTag('[REDACTED]')).toBeUndefined()
    expect(keptDeviceText(maskedDeviceTag('[REDACTED:a1b2c3]')!)).toBe('device a1b2c3 (kept)')
  })

  it('says what the server would refuse, by position and never with the udid', () => {
    const problems = deviceListProblems([
      { udid: UDID }, { udid: ` ${UDID}` }, {}, { udid: 'auto' }, { name: '{{data.phone}}' }, { group: 'ANY' },
    ], { provider: 'local', capabilities: { 'appium:options': { 'appium:udid': 'x' } }, options: { device: 'Pixel 8' } })
    expect(problems.map(problem => problem.text)).toEqual([
      'Device 2 has the same UDID as device 1.',
      'Device 3 names no device: set one of name, OS version, UDID.',
      "Device 4: auto names no device. Enter the device's UDID, or leave it out.",
      'Device 5: name may hold a {{secret.NAME}} reference and no other.',
      'Device 6: the local provider cannot choose a device by device group. Clear it.',
      "Capability udid names one device for every VUser: remove it, the list names each VUser's.",
      "Device cloud option device names one device for every VUser: remove it, the list names each VUser's.",
    ])
    expect(JSON.stringify(problems)).not.toContain(UDID)
    // Each names the row and field it is about, so an editor can link them.
    expect(problems.map(({ device, field }) => [device, field])).toEqual([
      [1, 'udid'], [2, undefined], [3, 'udid'], [4, 'name'], [5, 'group'], [undefined, undefined], [undefined, undefined],
    ])
    expect(deviceListProblems(Array.from({ length: 21 }, (_, index) => ({ udid: `phone-${index}` })), {})).toEqual([{ text: 'A group may have 20 devices; the list has 21.' }])
  })

  it('lets BrowserStack entries without a name share the one the script names, and asks for one when it names none', () => {
    const texts = (devices: object[], settings: object = {}, provider = 'browserstack') => deviceListProblems(devices, { provider, ...settings }).map(problem => problem.text)
    const unnamed = [{ name: 'Pixel 8' }, { platform_version: '14.0' }]
    expect(texts(unnamed)).toEqual(['Device 2: BrowserStack opens a device by its name. Enter one, or write the name such devices share as deviceName in the bstack:options capability.'])
    expect(deviceListProblems(unnamed, { provider: 'browserstack' })[0]).toMatchObject({ device: 1, field: 'name' })
    for (const settings of [
      { capabilities: { 'bstack:options': { deviceName: 'Galaxy S24' } } },
      { capabilities: { 'appium:deviceName': 'Galaxy S24' } },
      { capabilities: { device: 'Galaxy S24' } },
      { options: { device: 'Galaxy S24' } },
    ]) {
      expect(texts(unnamed, settings)).toEqual([])
      // With a name in every entry the shared one is refused.
      expect(texts([{ name: 'Pixel 8' }], settings)).toHaveLength(1)
      expect(texts(unnamed, settings, 'kobiton')).toHaveLength(1)
    }
    // Only a model is shared: a udid is one phone.
    expect(texts(unnamed, { capabilities: { 'appium:udid': 'x', deviceName: 'Galaxy S24' } })).toEqual(["Capability udid names one device for every VUser: remove it, the list names each VUser's."])
    // An entry that is wrong for another reason is not asked for a name, nor does it take the shared one.
    expect(texts([{ platform_version: '14\n15' }], { options: { device: 'Galaxy S24' } })).toEqual([
      'Device 1: OS version must be one line of at most 255 characters.',
      "Device cloud option device names one device for every VUser: remove it, the list names each VUser's.",
    ])
  })

  it('checks the text of each field as the server does', () => {
    const texts = (device: object, provider = 'kobiton') => deviceListProblems([device], { provider }).map(problem => problem.text)
    expect(texts({ group: 'ORG' })).toEqual(['Device 1: device group must be one of ANY, ORGANIZATION, KOBITON.'])
    expect(texts({ group: ' organization ' })).toEqual([])
    expect(texts({ group: '{{secret.GROUP}}' })).toEqual([])
    expect(texts({ name: 'x'.repeat(256) })).toEqual(['Device 1: name must be one line of at most 255 characters.'])
    expect(texts({ name: 'x'.repeat(255) })).toEqual([])
    expect(texts({ platform_version: '14\n15' })).toEqual(['Device 1: OS version must be one line of at most 255 characters.'])
    expect(texts({ udid: '[REDACTED:a1b2c3]' })).toEqual([])
    expect(texts({ udid: '[REDACTED]' })).toEqual(['Device 1: UDID is masked. Enter it again.'])
    expect(deviceListProblems([{ udid: 'auto' }, { udid: 'AUTO' }], {}).map(problem => problem.text.slice(0, 14))).toEqual(['Device 1: auto', 'Device 2: auto'])
  })

  it('leaves a script without a list alone, whatever its capabilities name', () => {
    expect(deviceListProblems([], { capabilities: { 'appium:udid': 'x', deviceName: 'y' }, options: { device: 'z' } })).toEqual([])
  })
})
