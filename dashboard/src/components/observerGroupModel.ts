// The backend's observer caps (pkg/api/goal_controller.go): an observer group
// is a diagnostic canary of a few real browsers, or of up to twenty devices.
export const OBSERVER_MAX_VUSERS = 5
export const DEVICE_OBSERVER_MAX_VUSERS = 20
export const LOAD_GROUP_MAX_VUSERS = 1_000_000

type GroupRole = 'load' | 'observer' | undefined
type GroupDemand = { vusers: number; stages?: Array<{ target_vusers?: number }> }

// The protocols whose scripts may be observers: a real browser reporting Web
// Vitals, or a real device driven through Appium. Keep in step with
// observerProtocol in pkg/api/goal_controller.go.
const OBSERVER_PROTOCOLS = new Set(['browser', 'appium'])

export function isObserverProtocol(protocol?: string): boolean {
  return OBSERVER_PROTOCOLS.has(protocol?.trim().toLowerCase() || '')
}

const OBSERVER_SCRIPT_REQUIRED = 'observer canaries require a browser or Appium script.'

/** Whether a validation message is the "this script cannot be an observer" one. */
export function isObserverScriptError(message?: string): boolean {
  return Boolean(message?.includes(OBSERVER_SCRIPT_REQUIRED))
}

/** The most VUsers an observer of this protocol may run; an unknown protocol takes the smaller cap. */
export function observerMaxVUsers(protocol: string | undefined): number {
  return protocol?.trim().toLowerCase() === 'appium' ? DEVICE_OBSERVER_MAX_VUSERS : OBSERVER_MAX_VUSERS
}

export function maxVUsersForRole(role: GroupRole, protocol: string | undefined): number {
  return role === 'observer' ? observerMaxVUsers(protocol) : LOAD_GROUP_MAX_VUSERS
}

export function maxSharedVUsersForRoles(groups: Array<{ role?: GroupRole; protocol?: string }>): number {
  return groups.reduce((limit, group) => Math.min(limit, maxVUsersForRole(group.role, group.protocol)), LOAD_GROUP_MAX_VUSERS)
}

export function clampVUsersForRole(value: number, role: GroupRole, protocol: string | undefined, minimum = 0): number {
  const finiteValue = Number.isFinite(value) ? Math.trunc(value) : minimum
  return Math.min(maxVUsersForRole(role, protocol), Math.max(minimum, finiteValue))
}

// The single definition of "this group's demand is owned by its stages".
// Every consumer -- the validator below, the effective-demand helper and the
// editors -- must agree on it, otherwise a surface can present a VUsers value
// the validator will not accept.
export function stagePeakVUsers(stages?: Array<{ target_vusers?: number }>): number {
  return (stages || []).reduce((peak, stage) => {
    const target = Number(stage.target_vusers)
    return Number.isFinite(target) ? Math.max(peak, target) : peak
  }, 0)
}

export function effectiveGroupVUsers(group: GroupDemand): number {
  const stagePeak = stagePeakVUsers(group.stages)
  return stagePeak > 0 ? stagePeak : Number(group.vusers) || 0
}

export function validateAggregateVUserDemand(groups: GroupDemand[], label = 'Test'): string | undefined {
  for (let groupIndex = 0; groupIndex < groups.length; groupIndex += 1) {
    const group = groups[groupIndex]
    if (!Number.isSafeInteger(Number(group.vusers)) || Number(group.vusers) < 0) {
      return `${label}: group ${groupIndex + 1} VUsers must be a non-negative whole number.`
    }
    for (let stageIndex = 0; stageIndex < (group.stages || []).length; stageIndex += 1) {
      const target = group.stages?.[stageIndex].target_vusers
      if (target !== undefined && (!Number.isSafeInteger(Number(target)) || Number(target) < 0)) {
        return `${label}: group ${groupIndex + 1} stage ${stageIndex + 1} target VUsers must be a non-negative whole number.`
      }
    }
    const stagePeak = stagePeakVUsers(group.stages)
    if (stagePeak > 0 && Number(group.vusers) !== stagePeak) {
      return `${label}: group ${groupIndex + 1} VUsers must match its peak stage target of ${stagePeak}.`
    }
  }
  const total = groups.reduce((sum, group) => sum + effectiveGroupVUsers(group), 0)
  if (!Number.isSafeInteger(total) || total > LOAD_GROUP_MAX_VUSERS) {
    return `${label}: aggregate peak demand cannot exceed ${LOAD_GROUP_MAX_VUSERS.toLocaleString()} VUsers.`
  }
  return undefined
}

export function validateGroupExecutionEnvelope({
  role,
  protocol,
  vusers,
  label,
}: {
  role: GroupRole
  protocol?: string
  vusers: number
  label: string
}): string | undefined {
  if (role === 'observer' && !isObserverProtocol(protocol)) {
    return `${label}: ${OBSERVER_SCRIPT_REQUIRED}`
  }
  const maximum = maxVUsersForRole(role, protocol)
  if (!Number.isSafeInteger(vusers)) {
    return `${label}: VUsers must be a positive whole number.`
  }
  if (vusers < 1 || vusers > maximum) {
    return role === 'observer'
      ? `${label}: observer canaries must use between 1 and ${maximum} VUsers.`
      : `${label}: load groups must use between 1 and ${LOAD_GROUP_MAX_VUSERS.toLocaleString()} VUsers.`
  }
  return undefined
}

export type StageTargetEntry = { target_vusers?: number; type?: string }

export type ObserverRoleClampSnapshot<TStage extends StageTargetEntry = StageTargetEntry> = {
  clampedVUsers: number
  clampedStages?: TStage[]
  previousVUsers: number
  previousStages?: TStage[]
}

export function sameStageTargetValues<TStage extends StageTargetEntry>(left?: TStage[], right?: TStage[]): boolean {
  if (!left || !right) return !left && !right
  if (left.length !== right.length) return false
  return left.every((stage, index) => stage.target_vusers === right[index].target_vusers)
}

export function scaleGroupStagesToPeak<TStage extends StageTargetEntry>(stages: TStage[], nextPeak: number): TStage[] {
  const currentPeak = stagePeakVUsers(stages)
  if (currentPeak <= 0 || nextPeak <= 0 || currentPeak === nextPeak) {
    return stages
  }
  return stages.map(stage => {
    const target = stage.target_vusers
    if (target === undefined || target <= 0) return stage
    if (target >= currentPeak) return { ...stage, target_vusers: nextPeak }
    return {
      ...stage,
      target_vusers: Math.max(1, Math.min(nextPeak, Math.round((target * nextPeak) / currentPeak))),
    }
  })
}

export function clampGroupIntoObserverRoleSnapshot<TStage extends StageTargetEntry>(
  group: { vusers: number; stages?: TStage[] },
  protocol: string | undefined,
): { patch: { vusers?: number; stages?: TStage[] }; snapshot?: ObserverRoleClampSnapshot<TStage> } {
  const clampedVUsers = clampVUsersForRole(group.vusers, 'observer', protocol, 1)
  const clampedStages = group.stages?.map(stage => ({
    ...stage,
    ...(stage.target_vusers !== undefined
      ? { target_vusers: clampVUsersForRole(stage.target_vusers, 'observer', protocol) }
      : {}),
  }))
  const vusersChanged = clampedVUsers !== group.vusers
  const stagesChanged = clampedStages !== undefined && !sameStageTargetValues(clampedStages, group.stages)
  const snapshot = vusersChanged || stagesChanged
    ? {
        clampedVUsers,
        clampedStages: stagesChanged ? clampedStages : group.stages,
        previousVUsers: group.vusers,
        previousStages: group.stages,
      }
    : undefined
  return {
    patch: {
      ...(vusersChanged ? { vusers: clampedVUsers } : {}),
      ...(stagesChanged ? { stages: clampedStages } : {}),
    },
    snapshot,
  }
}

/**
 * The role and size a brand-new group takes for its script: an Appium script
 * drives one real device per VUser, so its group starts as a one-device
 * observer. Not when the group already carries stages that no load shape
 * manages (keepLoad): those stages size it, so it starts as a load group the
 * author can change.
 */
export function newGroupRoleForScript(protocol: string | undefined, keepLoad: boolean): { role: 'observer'; vusers: 1 } | undefined {
  if (keepLoad || (protocol ?? '').trim().toLowerCase() !== 'appium') return undefined
  return { role: 'observer', vusers: 1 }
}

/** The size a load shape keeps an observer at: its own VUsers, within the observer cap. */
export function observerShapeSize(vusers: number, protocol: string | undefined): number {
  const size = Number.isFinite(vusers) ? Math.trunc(vusers) : 1
  return Math.min(observerMaxVUsers(protocol), Math.max(1, size))
}

/**
 * An observer group under a load shape: the shape's timeline with its VUser
 * targets set to the observer's own size, so the observer runs its few
 * browsers or devices for as long as the load groups run, and its VUsers
 * (the size) always equal its stage peak. A ramp-down keeps its own target
 * (within the size), so the observer winds down and stops with the shape.
 * The shape's numbers size only the load groups: they never change an
 * observer's size.
 */
export function observerWithinShape<TStage extends StageTargetEntry>(stages: TStage[], size: number): { vusers: number; stages: TStage[] } {
  return {
    vusers: size,
    stages: stages.map(stage => {
      if (stage.target_vusers === undefined) return stage
      return { ...stage, target_vusers: stage.type === 'ramp_down' ? Math.min(stage.target_vusers, size) : size }
    }),
  }
}

/**
 * The patch that makes a group running an Appium script a one-device observer: each Appium
 * VUser drives one device, so a group picks the observer role with one VUser unless its author
 * already chose otherwise. A group already an observer, or one whose stages own its demand, is
 * left alone. The snapshot restores the group's count if its script later leaves the observer
 * protocols.
 */
export function enterDeviceObserverRoleSnapshot<TStage extends StageTargetEntry>(
  group: { role?: GroupRole; vusers: number; stages?: TStage[] },
): { patch: { role?: 'observer'; vusers?: number }; snapshot?: ObserverRoleClampSnapshot<TStage> } {
  if (group.role === 'observer' || stagePeakVUsers(group.stages) > 0) return { patch: {} }
  return {
    patch: { role: 'observer', vusers: 1 },
    snapshot: group.vusers === 1
      ? undefined
      : { clampedVUsers: 1, clampedStages: group.stages, previousVUsers: group.vusers, previousStages: group.stages },
  }
}

/**
 * The size a one-device observer returns to when it leaves the observer role
 * for a load script: what its snapshot recorded, or, for a group that was
 * made an observer when it was created (so nothing was recorded), the
 * default load size.
 */
export function leaveDeviceObserverRoleSnapshot<TStage extends StageTargetEntry>(
  group: { vusers: number; stages?: TStage[] },
  snapshot: ObserverRoleClampSnapshot<TStage> | undefined,
  previousProtocol: string | undefined,
  defaultVUsers: number,
): { vusers?: number; stages?: TStage[] } {
  if (snapshot) return restoreObserverRoleSnapshot(group, snapshot)
  if ((previousProtocol ?? '').trim().toLowerCase() === 'appium' && group.vusers === 1 && stagePeakVUsers(group.stages) === 0) {
    return { vusers: defaultVUsers }
  }
  return {}
}

export function restoreObserverRoleSnapshot<TStage extends StageTargetEntry>(
  group: { vusers: number; stages?: TStage[] },
  snapshot?: ObserverRoleClampSnapshot<TStage>,
): { vusers?: number; stages?: TStage[] } {
  if (!snapshot) return {}
  if (group.vusers !== snapshot.clampedVUsers || !sameStageTargetValues(group.stages, snapshot.clampedStages)) {
    return {}
  }
  return {
    vusers: snapshot.previousVUsers,
    ...(snapshot.previousStages ? { stages: snapshot.previousStages } : {}),
  }
}

export function remapIndexMapOnRemove<T>(map: Map<number, T>, removedIndex: number): Map<number, T> {
  const next = new Map<number, T>()
  map.forEach((value, index) => {
    if (index < removedIndex) next.set(index, value)
    else if (index > removedIndex) next.set(index - 1, value)
  })
  return next
}
