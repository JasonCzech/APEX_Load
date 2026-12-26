import type { CapacitySweepConfig } from '../types/goals'
import type { ScriptConfig } from '../types/scripts'
import type { TrafficProfile } from '../types/trafficProfiles'
import { goalCalibrationGroupName } from './goalCalibrationModel'
import { trafficProfileMappingForGroup } from './trafficProfilePreviewModel'
import { stagePeakVUsers } from './observerGroupModel'
import { effectiveRuntimeValue, type RuntimeOverrideLayers } from './runtimeSettingsModel'
import { canonicalWorkloadModel } from './runtimeWorkspaceModel'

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

/** Why a group of one device offers no load stages. */
export const SINGLE_DEVICE_STAGES_NOTE = 'This group runs one device, so load stages do not apply to it: the device starts at the group’s start offset and runs to the end of the run.'

/** The same for a group whose saved stages lock its ramps; wayOut says how the author removes them there. */
export function singleDeviceHeldStagesNote(wayOut: string): string {
  return `${SINGLE_DEVICE_STAGES_NOTE} Its saved stages are kept for when it runs more devices; until they are removed, the ramps are off. ${wayOut}`
}

/** Added to an initialization option that a group of devices does not offer. */
export function groupInitUnavailableNote(group: { deviceCount?: number; singleDevice?: boolean }): string {
  return group.deviceCount ? ' (not with a device list)' : group.singleDevice ? ' (not with one device)' : ''
}

interface DeviceGroupFields {
  role?: 'load' | 'observer'
  vusers: number
  stages?: unknown[]
  initialization?: string
  /** Set by resolveDeviceGroup: an Appium group of one VUser and no device list. */
  singleDevice?: boolean
  /** What the source run reported of its Appium group: it has no device list. */
  singleDeviceCount?: number
  /** Set by resolveDeviceGroup: how many devices the group's effective list names. */
  deviceCount?: number
  deviceCountFromOverride?: boolean
  deviceCountUnknown?: boolean
}

/**
 * A group of one VUser and no device list, as the controller runs it
 * (normalizeSingleDeviceEntry in pkg/api): its device runs from the start
 * offset to the end of the run, so its stages, and the ramps they stand in
 * for, are left out, and it initializes per VUser. In a goal-oriented run the
 * stages of a load group are its goal's, and stay.
 */
function resolveSingleDevice<T extends DeviceGroupFields>(group: T, layers: Pick<RuntimeOverrideLayers, 'group' | 'scenario' | 'script'>, shaped: boolean, scenarioMode?: string): T {
  const stages = (group.stages ?? []) as Array<{ target_vusers?: number }>
  const peak = stagePeakVUsers(stages)
  if ((group.vusers || peak) !== 1 || (peak > 1 && !(shaped && group.role === 'observer'))) return group
  if (canonicalWorkloadModel(effectiveRuntimeValue('run_logic.workload_model', layers).value as string | undefined) === 'open') return group
  const dropStages = stages.length > 0 && (group.role === 'observer' || (scenarioMode || 'vuser_driven') === 'vuser_driven')
  return {
    ...group,
    singleDevice: true,
    ...(group.initialization === 'at_once' ? { initialization: 'at_runtime' } : {}),
    ...(dropStages ? { vusers: 1, stages: [] } : {}),
    ...(dropStages && 'ramp_up' in group ? { ramp_up: '', ramp_down: '' } : {}),
    ...(dropStages && 'rampUp' in group ? { rampUp: '', rampDown: '' } : {}),
  }
}

/**
 * A group as it runs, for display, validation and requests. A device group
 * takes its list's length for VUsers, and one without a role observes, as the
 * controller reads it; an observer leaves out the stages a load shape gave
 * it, which the controller drops as well. Without the script's config the
 * count a run reported (deviceCount) stands, unless an override row holds a
 * list, or held the run's and is gone: then only the controller knows, and
 * the author's count is sent for it to check. A run that reported
 * singleDeviceCount says in the same way that its script has no list. A group of one device without a
 * list is resolveSingleDevice's. Any other group comes back as it was.
 */
export function resolveDeviceGroup<T extends DeviceGroupFields>(group: T, { protocol, group: groupRow, scenario, script, shaped, scenarioMode }: {
  protocol: string | undefined
  group?: RuntimeOverrideLayers['group']
  scenario?: RuntimeOverrideLayers['scenario']
  script?: ScriptConfig
  /** The group's stages come from a load shape, not from its author. */
  shaped: boolean
  scenarioMode?: string
}): T {
  const known = deviceCount(protocol, { group: groupRow, scenario, script }) ?? (group.singleDeviceCount && !group.deviceCountFromOverride ? 0 : undefined)
  if (known === undefined && group.deviceCountFromOverride) {
    const unknown = { ...group, deviceCountUnknown: true }
    delete unknown.deviceCount
    return unknown
  }
  const count = known ?? group.deviceCount ?? 0
  if (count === 0) {
    const appium = (protocol ?? '').trim().toLowerCase() === 'appium'
    const resolve = (plain: T) => known === 0 && appium ? resolveSingleDevice(plain, { group: groupRow, scenario, script }, shaped, scenarioMode) : plain
    if (group.deviceCount === undefined) return resolve(group)
    const plain = { ...group }
    delete plain.deviceCount
    return resolve(plain)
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
