import type { CapacitySweepConfig } from '../types/goals'
import type { ScriptConfig } from '../types/scripts'
import type { TrafficProfile } from '../types/trafficProfiles'
import { goalCalibrationGroupName } from './goalCalibrationModel'
import { trafficProfileMappingForGroup } from './trafficProfilePreviewModel'
import { effectiveRuntimeValue, type RuntimeOverrideLayers } from './runtimeSettingsModel'

// A device group is a group whose effective Appium config names its devices
// (config.appium.devices): it runs one VUser per entry, so its count is the
// list's length and is never edited or sent.

/** "3 devices, 3 VUsers": what a device group shows in place of an editable count. */
export function deviceCountText(count: number): string {
  return `${count} device${count === 1 ? '' : 's'}, ${count} VUser${count === 1 ? '' : 's'}`
}

/** Why a live control does not act on a device group. */
export const DEVICE_GROUP_FIXED_COUNT_NOTE = 'Runs one VUser per listed device, so its VUsers cannot change during a run.'

/** The same where the group's own duration is not at hand; without the way out when the run's duration is fixed. */
export function deviceGroupLiveControlNote(durationFixed: boolean): string {
  return durationFixed ? DEVICE_GROUP_FIXED_COUNT_NOTE : `${DEVICE_GROUP_FIXED_COUNT_NOTE} To end only this group early, use Adjust run and shorten its duration.`
}

interface LiveDeviceGroup { name: string; vusers: number; device_count?: number }

/** The device groups that still run VUsers, which pausing all VUsers leaves alone. */
export function runningDeviceGroupNames(test: { groups?: LiveDeviceGroup[]; live_metrics?: { groups?: Record<string, { vusers?: number } | undefined> } }): string[] {
  return (test.groups ?? []).filter(group => group.device_count && (test.live_metrics?.groups?.[group.name]?.vusers ?? group.vusers) > 0).map(group => group.name)
}

/** Whether an override row, not the script, decides the device list. */
export function overridesSetDeviceList(layers: Pick<RuntimeOverrideLayers, 'group' | 'scenario'>): boolean {
  const { provenance } = effectiveRuntimeValue('appium.devices', layers)
  return provenance === 'group_override' || provenance === 'scenario_default'
}

/** The length of a group's effective device list, or undefined when only the missing script config could say. */
function deviceCount(protocol: string | undefined, layers: Pick<RuntimeOverrideLayers, 'group' | 'scenario' | 'script'>): number | undefined {
  if ((protocol ?? '').trim().toLowerCase() !== 'appium') return 0
  const { value } = effectiveRuntimeValue('appium.devices', layers)
  if (Array.isArray(value)) return value.length
  return layers.script || overridesSetDeviceList(layers) ? 0 : undefined
}

/** The shape whose CSV schedule drives every group's load (csvDrivenShapeID in pkg/api). */
export const CSV_DRIVEN_SHAPE_ID = 'csv-driven'

interface DeviceGroupFields {
  role?: 'load' | 'observer'
  vusers: number
  stages?: unknown[]
  /** Set by resolveDeviceGroup: how many devices the group's effective list names. */
  deviceCount?: number
  deviceCountFromOverride?: boolean
  deviceCountUnknown?: boolean
}

/**
 * A group as it runs, for display, validation and requests. A device group
 * takes its list's length for VUsers, and one without a role observes, as the
 * controller reads it; an observer leaves out the stages a load shape gave
 * it, which the controller drops as well. Without the script's config the
 * count a run reported (deviceCount) stands, unless an override row holds a
 * list, or held the run's and is gone: then only the controller knows, and
 * the author's count is sent for it to check. Any other group comes back as
 * it was.
 */
export function resolveDeviceGroup<T extends DeviceGroupFields>(group: T, { protocol, group: groupRow, scenario, script, shaped }: {
  protocol: string | undefined
  group?: RuntimeOverrideLayers['group']
  scenario?: RuntimeOverrideLayers['scenario']
  script?: ScriptConfig
  /** The group's stages come from a load shape, not from its author. */
  shaped: boolean
}): T {
  const known = deviceCount(protocol, { group: groupRow, scenario, script })
  if (known === undefined && group.deviceCountFromOverride) {
    const unknown = { ...group, deviceCountUnknown: true }
    delete unknown.deviceCount
    return unknown
  }
  const count = known ?? group.deviceCount ?? 0
  if (count === 0) {
    if (group.deviceCount === undefined) return group
    const plain = { ...group }
    delete plain.deviceCount
    return plain
  }
  const role = group.role ?? 'observer'
  return {
    ...group,
    role,
    vusers: count,
    deviceCount: count,
    ...(shaped && role === 'observer' && group.stages?.length ? { stages: [] } : {}),
  }
}

/** A group name as the controller compares it (normalizeEffectiveGroupName). */
function groupNameKey(name: string | undefined): string {
  return (name ?? '').trim().split(/\s+/).join(' ').toLowerCase()
}

/**
 * What a device list rules out in the rest of its scenario (pkg/api
 * device_groups.go): the first problem as a sentence, or ''.
 */
export function deviceGroupsProblem(
  groups: ReadonlyArray<DeviceGroupFields & { name?: string; scriptName?: string; initialization?: string }>,
  { scenarioMode, targetTps, trafficProfile, capacitySweep, shapeId = '', shaped = false }: {
    scenarioMode?: string
    targetTps?: number
    trafficProfile?: TrafficProfile
    /** The goal's workload_shape_config.capacity_sweep. */
    capacitySweep?: CapacitySweepConfig
    /** The scenario's workload_shape_id. */
    shapeId?: string
    /** A load shape sets the stages, so the author cannot remove them. */
    shaped?: boolean
  },
): string {
  const sizedByTps = scenarioMode === 'goal_oriented' && targetTps !== undefined && trafficProfile?.runtime_target !== 'tps'
  const sweptGroup = groupNameKey(capacitySweep?.group)
  for (let index = 0; index < groups.length; index += 1) {
    const group = groups[index]
    if (!group.deviceCount) continue
    // An unnamed group runs under a name made from its script's, which a mapping may use.
    const name = group.name?.trim() || (group.scriptName ? goalCalibrationGroupName('', group.scriptName, index, groups.length) : '')
    const label = name || `Group ${index + 1}`
    if (shapeId === CSV_DRIVEN_SHAPE_ID) return `${label}: a CSV-driven scenario sets every group's VUsers, so it cannot hold a group with a device list. Remove the group, or its device list.`
    if (trafficProfileMappingForGroup(trafficProfile, name)) return `${label}: a traffic profile cannot drive a group with a device list, which runs one VUser per device. Remove its mapping, or its device list.`
    if (sweptGroup && sweptGroup === groupNameKey(name)) return `${label}: a capacity sweep cannot change the VUsers of a group with a device list. Name another group in the sweep, or remove the device list.`
    if (group.stages?.length) return `${label}: a group with a device list runs one VUser per device from start to end, so it takes no stages. ${shaped ? 'Make it an observer, which keeps its own VUsers beside the load shape, or remove its device list.' : 'Remove its stages.'}`
    if (group.initialization === 'at_once') return `${label}: a group with a device list cannot share one initialization. Initialize it per VUser.`
    if (sizedByTps && group.role !== 'observer') return `${label}: a target TPS cannot change the VUsers of a group with a device list. Make it an observer, or remove its device list.`
  }
  if ((capacitySweep || sizedByTps) && groups.length > 0 && groups.every(group => group.deviceCount)) {
    return `A ${capacitySweep ? 'capacity sweep' : 'target TPS'} needs a group whose load can change: every group here has a device list, which fixes it at one VUser per device.`
  }
  return ''
}
