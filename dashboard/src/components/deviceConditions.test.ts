import { describe, expect, it } from 'vitest'

import { deviceHeatText, deviceKindText, deviceModelText, deviceSystemName, deviceWindowText } from './deviceConditions'

describe('deviceConditions', () => {
  it('labels a simulator and a device nobody confirmed, and neither a real one nor an older run', () => {
    expect(deviceModelText('iPad', 'simulator')).toBe('iPad (simulator, not iPad performance)')
    expect(deviceModelText('', 'not_confirmed')).toBe('device not confirmed')
    expect(deviceModelText('iPad15,3', 'real')).toBe('iPad15,3')
    expect(deviceKindText(undefined)).toBe('')
  })

  it('says a device was hot from serious on, with a missing reading as not known, and never of a simulator', () => {
    expect(deviceHeatText({ device_kind: 'real', model: 'iPad15,3', thermal_start: 'nominal', thermal_end: 'serious' })).toBe('the iPad was hot; it may have slowed itself down (thermal state: nominal at the start, serious at the end)')
    expect(deviceHeatText({ device_kind: 'real', model: 'iPhone17,1', thermal_start: 'critical' })).toBe('the iPhone was hot; it may have slowed itself down (thermal state: critical at the start, not known at the end)')
    expect(deviceHeatText({ device_kind: 'not_confirmed', thermal_start: 'fair', thermal_end: 'serious' })).toMatch(/^the device was hot;/)
    expect(deviceHeatText({ device_kind: 'real', thermal_start: 'nominal', thermal_end: 'fair' })).toBe('')
    expect(deviceHeatText({ device_kind: 'simulator', thermal_start: 'critical' })).toBe('')
    expect(deviceHeatText({})).toBe('')
  })

  it('says iPadOS of an iPad only', () => {
    expect(['iPad15,3', 'iPad', 'iPhone17,1', '', undefined].map(deviceSystemName)).toEqual(['iPadOS', 'iPadOS', 'iOS', 'iOS', 'iOS'])
  })

  it('joins the window and how it was held, as far as known', () => {
    expect(deviceWindowText({ window_size: '820x1180', orientation: 'portrait' })).toBe('820x1180 portrait')
    expect(deviceWindowText({ orientation: 'landscape' })).toBe('landscape')
    expect(deviceWindowText({})).toBe('')
  })
})
