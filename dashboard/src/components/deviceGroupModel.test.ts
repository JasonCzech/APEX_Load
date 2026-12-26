import { describe, expect, it } from 'vitest'

import type { ScriptConfig } from '../types/scripts'
import type { TrafficProfile } from '../types/trafficProfiles'
import { deviceCountText, deviceGroupsProblem, groupInitUnavailableNote, resolveDeviceGroup } from './deviceGroupModel'

const listed = { base_url: '', appium: { devices: [{ name: 'Pixel 8' }, { name: 'Pixel 7' }, { name: 'Galaxy S24' }] } } as ScriptConfig
const plain = { base_url: '', appium: {} } as ScriptConfig
const stages = [{ type: 'hold', duration: '1m', target_vusers: 2 }]

describe('resolveDeviceGroup', () => {
  it('sizes a group by its list and makes one without a role an observer', () => {
    expect(resolveDeviceGroup({ vusers: 10 }, { protocol: 'appium', script: listed, shaped: false })).toEqual({ role: 'observer', vusers: 3, deviceCount: 3 })
    expect(resolveDeviceGroup({ role: 'load' as const, vusers: 10 }, { protocol: 'appium', script: listed, shaped: false })).toEqual({ role: 'load', vusers: 3, deviceCount: 3 })
    expect(deviceCountText(3)).toBe('3 devices, 3 VUsers')
    expect(deviceCountText(1)).toBe('1 device, 1 VUser')
  })

  it('returns every other group as the same object', () => {
    for (const [protocol, script] of [['appium', plain], ['http', listed], ['browser', listed], [undefined, undefined], ['appium', undefined]] as const) {
      const group = { role: 'observer' as const, vusers: 2, stages }
      expect(resolveDeviceGroup(group, { protocol, script, shaped: true })).toBe(group)
    }
  })

  it('takes the whole list of the highest layer that has one, and none for an explicit empty one', () => {
    const row = (devices: unknown[]) => ({ override_fields: ['appium.devices'], appium: { devices } }) as never
    const size = (layers: { group?: never; scenario?: never }) => resolveDeviceGroup<{ vusers: number; deviceCount?: number }>({ vusers: 2 }, { protocol: 'appium', script: listed, shaped: false, ...layers }).deviceCount
    expect(size({ scenario: row([{ name: 'A' }, { name: 'B' }]) })).toBe(2)
    expect(size({ scenario: row([{ name: 'A' }, { name: 'B' }]), group: row([{ udid: '[REDACTED:a1b2c3]' }]) })).toBe(1)
    expect(size({ group: row([]) })).toBeUndefined()
  })

  it('drops a load shape\'s stages from an observer, and no one else\'s', () => {
    const resolve = (role: 'load' | 'observer', shaped: boolean) => resolveDeviceGroup({ role, vusers: 2, stages }, { protocol: 'appium', script: listed, shaped }).stages
    expect(resolve('observer', true)).toEqual([])
    expect(resolve('observer', false)).toBe(stages)
    expect(resolve('load', true)).toBe(stages)
  })

  it('keeps the count a run reported until the script says otherwise', () => {
    const group = { role: 'observer' as const, vusers: 0, deviceCount: 4 }
    expect(resolveDeviceGroup(group, { protocol: 'appium', shaped: false })).toEqual({ role: 'observer', vusers: 4, deviceCount: 4 })
    expect(resolveDeviceGroup(group, { protocol: 'appium', script: plain, shaped: false })).toEqual({ role: 'observer', vusers: 0 })
    expect(resolveDeviceGroup(group, { protocol: 'http', shaped: false })).toEqual({ role: 'observer', vusers: 0 })
  })

  it('does not take a reported count for the script\'s once the override row it came from is gone', () => {
    const group = { role: 'observer' as const, vusers: 2, deviceCount: 2, deviceCountFromOverride: true }
    const row = { override_fields: ['appium.devices'], appium: { devices: [{ name: 'A' }, { name: 'B' }] } } as never
    expect(resolveDeviceGroup(group, { protocol: 'appium', group: row, shaped: false }).deviceCount).toBe(2)
    expect(resolveDeviceGroup(group, { protocol: 'appium', scenario: row, shaped: false }).deviceCount).toBe(2)
    expect(resolveDeviceGroup(group, { protocol: 'appium', shaped: false })).toEqual({ role: 'observer', vusers: 2, deviceCountFromOverride: true, deviceCountUnknown: true })
  })
})

describe('a group of one device without a list', () => {
  const ramp = [{ type: 'ramp_up', duration: '30s', target_vusers: 1 }, { type: 'hold', duration: '5m', target_vusers: 1 }]
  const ipad = { role: 'observer' as const, vusers: 1, stages: ramp, initialization: 'at_once', ramp_up: '30s', ramp_down: '30s' }
  const at = { protocol: 'appium', script: plain, shaped: true }

  it('runs from its start offset to the end, whoever wrote its stages, and initializes per VUser', () => {
    const alone = { ...ipad, stages: [], initialization: 'at_runtime', ramp_up: '', ramp_down: '', singleDevice: true }
    expect(resolveDeviceGroup(ipad, at)).toEqual(alone)
    expect(resolveDeviceGroup(ipad, { ...at, shaped: false })).toEqual(alone)
    expect(resolveDeviceGroup({ ...ipad, role: 'load' as const }, { ...at, shaped: false })).toEqual({ ...alone, role: 'load' })
    // A shape's own numbers size the load, not the device.
    expect(resolveDeviceGroup({ ...ipad, stages: [{ target_vusers: 40 }] }, at).stages).toEqual([])
    expect(groupInitUnavailableNote(alone)).toBe(' (not with one device)')
    expect(groupInitUnavailableNote({ deviceCount: 2 })).toBe(' (not with a device list)')
    expect(groupInitUnavailableNote({})).toBe('')
  })

  it('keeps its own ramps when no stages stand in for them', () => {
    expect(resolveDeviceGroup({ ...ipad, stages: [] }, at)).toMatchObject({ ramp_up: '30s', ramp_down: '30s', singleDevice: true })
  })

  it.each([
    ['no target', { target_vusers: undefined }, undefined, 'Stage 2 needs target VUsers.'],
    ['a target of 0', { target_vusers: 0 }, undefined, 'Stage 2 needs target VUsers.'],
    ['no duration', { duration: '' }, undefined, 'Stage 2 needs a duration.'],
    ['a target TPS', { target_tps: 5 }, undefined, 'Stage 2 has a target TPS, which this scenario does not use. Clear it and set target VUsers.'],
    ['no target, with a goal', { target_vusers: undefined }, 'goal_oriented', 'Stage 2 needs target VUsers or a target TPS.'],
    ['a target TPS of 0, with a goal', { target_tps: 0 }, 'goal_oriented', 'Stage 2 needs a target TPS above 0.'],
  ])('keeps its stages in view while one has %s', (_, patch, scenarioMode, problem) => {
    const group = { ...ipad, stages: [ramp[0], { ...ramp[1], ...patch }] }
    expect(resolveDeviceGroup(group, { ...at, shaped: false, scenarioMode })).toEqual({ ...group, singleDeviceStagesProblem: problem })
    // The controller does not check the stages a load shape gave an observer.
    expect(resolveDeviceGroup(group, { ...at, scenarioMode })).toMatchObject({ singleDevice: true, stages: [] })
  })

  it('takes a ramp down without a target as finished', () => {
    const group = { ...ipad, stages: [...ramp, { type: 'ramp_down', duration: '1m' }] }
    expect(resolveDeviceGroup(group, { ...at, shaped: false })).toMatchObject({ singleDevice: true, stages: [] })
  })

  it('leaves alone what the controller leaves alone', () => {
    const open = { ...plain, run_logic: { workload_model: 'open' } } as ScriptConfig
    const two = { ...ipad, vusers: 2, stages: ramp.map(stage => ({ ...stage, target_vusers: 2 })) }
    for (const [group, layers] of [[two, at], [ipad, { ...at, script: open }], [ipad, { ...at, protocol: 'browser' }], [ipad, { ...at, script: undefined }]] as const) {
      expect(resolveDeviceGroup(group, layers)).toBe(group)
    }
    const goal = resolveDeviceGroup({ ...ipad, role: 'load' as const }, { ...at, scenarioMode: 'goal_oriented' })
    expect(goal.stages).toBe(ramp)
    expect(goal.initialization).toBe('at_runtime')
  })
})

describe('deviceGroupsProblem', () => {
  const phones = { name: 'Phones', role: 'observer' as const, vusers: 3, deviceCount: 3 }
  const buyers = { name: 'Buyers', vusers: 50, stages, initialization: 'at_once' }
  const profile = (group: string, target: 'tps' | 'vusers' = 'vusers') => ({ runtime_target: target, mappings: [{ group_name: group, points: [] }] }) as unknown as TrafficProfile

  it('says nothing for a device observer beside a load group', () => {
    expect(deviceGroupsProblem([buyers, phones], { scenarioMode: 'goal_oriented', targetTps: 20, trafficProfile: undefined })).toBe('')
    expect(deviceGroupsProblem([buyers, phones], { trafficProfile: profile('Buyers') })).toBe('')
    expect(deviceGroupsProblem([buyers], { shapeId: 'csv-driven', trafficProfile: profile('Buyers') })).toBe('')
  })

  it('refuses what would resize the group', () => {
    expect(deviceGroupsProblem([phones, buyers], { shapeId: 'csv-driven' })).toContain('CSV-driven')
    expect(deviceGroupsProblem([phones, buyers], { trafficProfile: profile(' phones ') })).toContain('traffic profile cannot drive')
    expect(deviceGroupsProblem([{ ...phones, stages }], {})).toContain('Remove its stages.')
    // An unnamed group is mapped by the name its run gives it.
    const unnamed = { ...phones, name: '', scriptName: 'iPad Search' }
    expect(deviceGroupsProblem([unnamed], { trafficProfile: profile('iPad Search') })).toContain('iPad Search: a traffic profile cannot drive')
    expect(deviceGroupsProblem([unnamed, buyers], { trafficProfile: profile('iPad Search (#1)') })).toContain('traffic profile cannot drive')
    expect(deviceGroupsProblem([unnamed, buyers], { trafficProfile: profile('iPad Search') })).toBe('')
    expect(deviceGroupsProblem([{ ...phones, role: 'load', stages }], { shaped: true })).toContain('Make it an observer')
    expect(deviceGroupsProblem([{ ...phones, initialization: 'at_once' }], {})).toContain('Initialize it per VUser')
  })

  it('refuses a capacity sweep that names a device group, or that has no other group', () => {
    const sweep = (group?: string) => ({ capacitySweep: { ...(group === undefined ? {} : { group }), levels: [2, 4], measure_duration: '1m' } })
    const plain = { name: 'Buyers', vusers: 50 }
    const lab = { ...phones, name: 'Lab phones' }
    expect(deviceGroupsProblem([plain, lab], sweep('  lab   PHONES '))).toContain('Lab phones: a capacity sweep cannot change')
    // An unnamed group is swept by the name its run gives it.
    expect(deviceGroupsProblem([{ ...phones, name: '', scriptName: 'iPad Search' }], sweep('iPad Search'))).toContain('iPad Search: a capacity sweep cannot change')
    expect(deviceGroupsProblem([phones, lab], sweep())).toMatch(/^A capacity sweep needs .*every group here has a device list/)
    expect(deviceGroupsProblem([phones], sweep('Buyers'))).toContain('A capacity sweep needs')
    // An observer beside a load group is held out of an unnamed sweep.
    for (const group of [undefined, '', 'Buyers']) expect(deviceGroupsProblem([plain, lab], sweep(group))).toBe('')
    expect(deviceGroupsProblem([plain], sweep('Buyers'))).toBe('')
  })

  it('refuses a target TPS only for a load-role device group, or when every group has a list', () => {
    const goal = { scenarioMode: 'goal_oriented', targetTps: 20 }
    expect(deviceGroupsProblem([buyers, { ...phones, role: 'load' }], goal)).toContain('Phones: a target TPS')
    expect(deviceGroupsProblem([buyers, { ...phones, role: 'load' }], { scenarioMode: 'goal_oriented' })).toBe('')
    expect(deviceGroupsProblem([buyers, { ...phones, role: 'load' }], { scenarioMode: 'vuser_driven', targetTps: 20 })).toBe('')
    expect(deviceGroupsProblem([phones], goal)).toContain('every group here has a device list')
    expect(deviceGroupsProblem([phones], { ...goal, trafficProfile: profile('Buyers', 'tps') })).toBe('')
  })
})
