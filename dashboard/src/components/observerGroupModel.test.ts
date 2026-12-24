import { describe, expect, it } from 'vitest'

import {
  observerMaxVUsers,
  observerShapeSize,
  observerWithinShape,
  leaveDeviceObserverRoleSnapshot,
  clampGroupIntoObserverRoleSnapshot,
  clampVUsersForRole,
  enterDeviceObserverRoleSnapshot,
  isObserverProtocol,
  isObserverScriptError,
  LOAD_GROUP_MAX_VUSERS,
  newGroupRoleForScript,
  maxSharedVUsersForRoles,
  maxVUsersForRole,
  OBSERVER_MAX_VUSERS,
  remapIndexMapOnRemove,
  restoreObserverRoleSnapshot,
  validateAggregateVUserDemand,
  validateGroupExecutionEnvelope,
} from './observerGroupModel'

describe('observerGroupModel', () => {
  it('lets browser and Appium scripts be observers, and no others', () => {
    expect(isObserverProtocol('browser')).toBe(true)
    expect(isObserverProtocol(' Appium ')).toBe(true)
    expect(isObserverProtocol('http')).toBe(false)
    expect(isObserverProtocol(undefined)).toBe(false)
    expect(validateGroupExecutionEnvelope({ role: 'observer', protocol: 'appium', vusers: 1, label: 'Device' })).toBeUndefined()
    const refused = validateGroupExecutionEnvelope({ role: 'observer', protocol: 'http', vusers: 1, label: 'API' })
    expect(refused).toBe('API: observer canaries require a browser or Appium script.')
    expect(isObserverScriptError(refused)).toBe(true)
    expect(isObserverScriptError(validateGroupExecutionEnvelope({ role: 'observer', protocol: 'appium', vusers: 99, label: 'Device' }))).toBe(false)
  })

  it('starts a new Appium group as a one-device observer unless a load shape owns its stages', () => {
    expect(newGroupRoleForScript('appium', false)).toEqual({ role: 'observer', vusers: 1 })
    expect(newGroupRoleForScript('appium', true)).toBeUndefined()
    expect(newGroupRoleForScript('browser', false)).toBeUndefined()
    expect(newGroupRoleForScript(undefined, false)).toBeUndefined()
  })

  it('makes an Appium group a one-device observer and restores it when the script changes back', () => {
    const entered = enterDeviceObserverRoleSnapshot({ role: 'load', vusers: 10, stages: [] })
    expect(entered.patch).toEqual({ role: 'observer', vusers: 1 })
    expect(restoreObserverRoleSnapshot({ vusers: 1, stages: [] }, entered.snapshot)).toEqual({ vusers: 10, stages: [] })
    // Already one VUser: nothing to restore.
    expect(enterDeviceObserverRoleSnapshot({ vusers: 1 })).toEqual({ patch: { role: 'observer', vusers: 1 }, snapshot: undefined })
    // An observer the author set up, or a group whose stages own its demand, is left alone.
    expect(enterDeviceObserverRoleSnapshot({ role: 'observer', vusers: 3 })).toEqual({ patch: {} })
    expect(enterDeviceObserverRoleSnapshot({ role: 'load', vusers: 4, stages: [{ target_vusers: 4 }] })).toEqual({ patch: {} })
  })

  it('caps a shared profile at the most restrictive group role', () => {
    expect(maxSharedVUsersForRoles([{ role: 'load', protocol: 'http' }, { role: 'observer', protocol: 'browser' }])).toBe(OBSERVER_MAX_VUSERS)
    expect(maxSharedVUsersForRoles([{ role: 'load' }, { role: 'load' }])).toBe(LOAD_GROUP_MAX_VUSERS)
  })

  it('matches backend observer and load-group limits', () => {
    expect(maxVUsersForRole('observer', 'browser')).toBe(5)
    expect(maxVUsersForRole('load', 'browser')).toBe(1_000_000)
    expect(validateGroupExecutionEnvelope({ role: 'load', protocol: 'http', vusers: 1_000_000, label: 'Load' })).toBeUndefined()
    expect(validateGroupExecutionEnvelope({ role: 'load', protocol: 'http', vusers: 1_000_001, label: 'Load' })).toContain('1,000,000')
  })

  it('caps observers by protocol: twenty devices, five of anything else', () => {
    expect(observerMaxVUsers('appium')).toBe(20)
    expect(observerMaxVUsers(' Appium ')).toBe(20)
    for (const protocol of ['browser', 'http', '', undefined]) expect(observerMaxVUsers(protocol)).toBe(5)
    expect(maxVUsersForRole('load', 'appium')).toBe(LOAD_GROUP_MAX_VUSERS)
    expect(maxSharedVUsersForRoles([{ role: 'observer', protocol: 'appium' }, { role: 'load' }])).toBe(20)
    expect(clampVUsersForRole(30, 'observer', 'appium')).toBe(20)
    expect(observerShapeSize(12, 'appium')).toBe(12)
    expect(observerShapeSize(12, 'browser')).toBe(5)
    const observer = (protocol: string, vusers: number) => validateGroupExecutionEnvelope({ role: 'observer', protocol, vusers, label: 'Phones' })
    expect(observer('appium', 20)).toBeUndefined()
    expect(observer('appium', 21)).toBe('Phones: observer canaries must use between 1 and 20 VUsers.')
    expect(observer('browser', 6)).toBe('Phones: observer canaries must use between 1 and 5 VUsers.')
    expect(clampGroupIntoObserverRoleSnapshot({ vusers: 12 }, 'appium')).toEqual({ patch: {}, snapshot: undefined })
  })

  it('rejects fractional VUsers and fractional stage targets', () => {
    expect(validateGroupExecutionEnvelope({ role: 'load', protocol: 'http', vusers: 1.5, label: 'Load' })).toContain('whole number')
    expect(validateAggregateVUserDemand([
      { vusers: 2, stages: [{ target_vusers: 1.5 }] },
    ])).toContain('stage 1 target VUsers must be a non-negative whole number')
  })

  it('enforces aggregate peak demand and the staged VUser invariant', () => {
    expect(validateAggregateVUserDemand([
      { vusers: 600_000 },
      { vusers: 400_000, stages: [{ target_vusers: 400_000 }] },
    ])).toBeUndefined()
    expect(validateAggregateVUserDemand([
      { vusers: 600_001 },
      { vusers: 400_000, stages: [{ target_vusers: 400_000 }] },
    ])).toContain(`${LOAD_GROUP_MAX_VUSERS.toLocaleString()} VUsers`)
    expect(validateAggregateVUserDemand([
      { vusers: 5, stages: [{ target_vusers: 10 }] },
    ], 'Scenario')).toBe('Scenario: group 1 VUsers must match its peak stage target of 10.')
  })

  // clampVUsersForRole is the silent half of the VUser envelope: it rewrites the
  // operator's number instead of reporting an error, so its ceilings, floor and
  // non-finite handling need to be pinned directly rather than inferred from the
  // validators above.
  it('clamps VUser input to the role ceiling and the requested floor', () => {
    expect(clampVUsersForRole(LOAD_GROUP_MAX_VUSERS + 1, 'load', undefined)).toBe(LOAD_GROUP_MAX_VUSERS)
    expect(clampVUsersForRole(LOAD_GROUP_MAX_VUSERS, 'load', undefined)).toBe(LOAD_GROUP_MAX_VUSERS)
    expect(clampVUsersForRole(OBSERVER_MAX_VUSERS + 1, 'observer', undefined)).toBe(OBSERVER_MAX_VUSERS)
    // An unset role is a load group, not an observer canary.
    expect(clampVUsersForRole(5_000, undefined, undefined)).toBe(5_000)
    expect(clampVUsersForRole(-1, 'load', undefined)).toBe(0)
    expect(clampVUsersForRole(-1, 'load', undefined, 1)).toBe(1)
    expect(clampVUsersForRole(12.9, 'load', undefined)).toBe(12)
    expect(clampVUsersForRole(Number.NaN, 'load', undefined)).toBe(0)
    expect(clampVUsersForRole(Number.NaN, 'load', undefined, 1)).toBe(1)
    expect(clampVUsersForRole(Number.POSITIVE_INFINITY, 'observer', undefined)).toBe(0)
  })

  it('snapshots and restores observer clamps unless edited while observer, and remaps index maps', () => {
    const stages = [{ target_vusers: 50 }, { target_vusers: 100 }, { target_vusers: undefined }]
    const { patch, snapshot } = clampGroupIntoObserverRoleSnapshot({ vusers: 100, stages }, 'browser')
    expect(patch.vusers).toBe(5)
    expect(patch.stages?.map(stage => stage.target_vusers)).toEqual([5, 5, undefined])
    expect(restoreObserverRoleSnapshot({ vusers: patch.vusers!, stages: patch.stages }, snapshot)).toEqual({
      vusers: 100,
      stages,
    })
    expect(restoreObserverRoleSnapshot({ vusers: 4, stages: [{ target_vusers: 4 }] }, snapshot)).toEqual({})

    const map = new Map([[0, 'a'], [1, 'b'], [2, 'c']])
    expect([...remapIndexMapOnRemove(map, 1).entries()]).toEqual([[0, 'a'], [1, 'c']])
  })

  it('returns a one-device observer that leaves for a load script to its recorded size, or else the load default', () => {
    const snapshot = { clampedVUsers: 1, clampedStages: undefined, previousVUsers: 7, previousStages: undefined }
    expect(leaveDeviceObserverRoleSnapshot({ vusers: 1 }, snapshot, 'appium', 10)).toEqual({ vusers: 7 })
    expect(leaveDeviceObserverRoleSnapshot({ vusers: 1 }, undefined, 'appium', 10)).toEqual({ vusers: 10 })
    // The author changed the size, the observer ran a browser script, or stages own the size: left alone.
    expect(leaveDeviceObserverRoleSnapshot({ vusers: 3 }, undefined, 'appium', 10)).toEqual({})
    expect(leaveDeviceObserverRoleSnapshot({ vusers: 1 }, undefined, 'browser', 10)).toEqual({})
    expect(leaveDeviceObserverRoleSnapshot({ vusers: 1, stages: [{ target_vusers: 1 }] }, undefined, 'appium', 10)).toEqual({})
  })

  it('runs an observer at its own size on every stage of a shape, whatever the shape\'s load numbers', () => {
    const ramp = [{ target_vusers: 2 }, { target_vusers: 8 }, { target_vusers: 0 }]
    expect(observerWithinShape(ramp, 1)).toEqual({ vusers: 1, stages: [{ target_vusers: 1 }, { target_vusers: 1 }, { target_vusers: 1 }] })
    // A shape that peaks below the observer's size does not lower it.
    expect(observerWithinShape([{ target_vusers: 1 }], 3)).toEqual({ vusers: 3, stages: [{ target_vusers: 3 }] })
    // A ramp-down keeps its own target, so the observer winds down with the shape.
    expect(observerWithinShape([{ type: 'ramp_up', target_vusers: 40 }, { type: 'ramp_down', target_vusers: 0 }], 2).stages)
      .toEqual([{ type: 'ramp_up', target_vusers: 2 }, { type: 'ramp_down', target_vusers: 0 }])
    // Stages without VUser targets (a TPS shape) are left as they are.
    expect(observerWithinShape([{}], 2)).toEqual({ vusers: 2, stages: [{}] })
  })
})
