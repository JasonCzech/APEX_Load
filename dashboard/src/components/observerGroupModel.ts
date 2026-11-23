export const OBSERVER_MAX_VUSERS = 10
export const LOAD_GROUP_MAX_VUSERS = 1_000_000

type GroupRole = 'load' | 'observer' | undefined
type GroupDemand = { vusers: number; stages?: Array<{ target_vusers?: number }> }

export function maxVUsersForRole(role: GroupRole): number {
  return role === 'observer' ? OBSERVER_MAX_VUSERS : LOAD_GROUP_MAX_VUSERS
}

export function maxSharedVUsersForRoles(roles: GroupRole[]): number {
  return roles.reduce((limit, role) => Math.min(limit, maxVUsersForRole(role)), LOAD_GROUP_MAX_VUSERS)
}

export function clampVUsersForRole(value: number, role: GroupRole, minimum = 0): number {
  const finiteValue = Number.isFinite(value) ? Math.trunc(value) : minimum
  return Math.min(maxVUsersForRole(role), Math.max(minimum, finiteValue))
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
  if (role === 'observer' && protocol?.trim().toLowerCase() !== 'browser') {
    return `${label}: observer canaries require a browser-protocol script.`
  }
  const maximum = maxVUsersForRole(role)
  if (!Number.isSafeInteger(vusers)) {
    return `${label}: VUsers must be a positive whole number.`
  }
  if (vusers < 1 || vusers > maximum) {
    return role === 'observer'
      ? `${label}: observer canaries must use between 1 and ${OBSERVER_MAX_VUSERS} VUsers.`
      : `${label}: load groups must use between 1 and ${LOAD_GROUP_MAX_VUSERS.toLocaleString()} VUsers.`
  }
  return undefined
}

export type StageTargetEntry = { target_vusers?: number }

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
): { patch: { vusers?: number; stages?: TStage[] }; snapshot?: ObserverRoleClampSnapshot<TStage> } {
  const clampedVUsers = clampVUsersForRole(group.vusers, 'observer', 1)
  const clampedStages = group.stages?.map(stage => ({
    ...stage,
    ...(stage.target_vusers !== undefined
      ? { target_vusers: clampVUsersForRole(stage.target_vusers, 'observer') }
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
