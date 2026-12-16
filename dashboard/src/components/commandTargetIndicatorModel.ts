import type { CommandGroup } from './commandCenterScenarioRows'

function formatTargetNumber(value: number, digits = 0) {
  return Number.isFinite(value)
    ? value.toLocaleString(undefined, { maximumFractionDigits: digits, minimumFractionDigits: digits })
    : '0'
}

export function formatCommandTargetValue(value: number, mode: CommandGroup['targetMode']) {
  return mode === 'tps'
    ? `${formatTargetNumber(value, 1)} TPS`
    : `${formatTargetNumber(value)} VUsers`
}

function clampPercent(value: number) {
  if (!Number.isFinite(value)) return 0
  return Math.max(0, Math.min(100, value))
}

export function loadIndicatorPercent(value: number, min: number, max: number) {
  if (max <= min) return 0
  return clampPercent(((value - min) / (max - min)) * 100)
}

function finiteLoadValue(value: unknown) {
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : 0
}

export function maxVisibleVuserLoad(
  groups: ReadonlyArray<Pick<CommandGroup, 'current' | 'target' | 'targetVusers' | 'activeVuserRamp'>>,
) {
  return groups.reduce(
    (maxValue, group) =>
      Math.max(
        maxValue,
        finiteLoadValue(group.current),
        finiteLoadValue(group.target),
        finiteLoadValue(group.targetVusers),
        finiteLoadValue(group.activeVuserRamp?.target_vusers),
      ),
    0,
  )
}
