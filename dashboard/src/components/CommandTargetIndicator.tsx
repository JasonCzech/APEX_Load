import type { VUserRampStatus } from '../types'
import type { CommandGroup } from './commandCenterScenarioRows'
import { formatCommandTargetValue, loadIndicatorPercent } from './commandTargetIndicatorModel'

/** Compact proportional rail showing current, active ramp/committed, and staged target load. */
export function CommandTargetIndicator({
  mode,
  min,
  max,
  currentValue,
  targetValue,
  committedValue,
  activeRamp,
}: {
  mode: CommandGroup['targetMode']
  min: number
  max: number
  currentValue: number
  targetValue: number
  committedValue: number
  activeRamp?: VUserRampStatus
}) {
  const currentPct = loadIndicatorPercent(currentValue, min, max)
  const targetPct = loadIndicatorPercent(targetValue, min, max)
  const leftPct = Math.min(currentPct, targetPct)
  const widthPct = Math.abs(targetPct - currentPct)
  const showCommittedTarget = mode === 'vusers' && committedValue !== targetValue
  return (
    <div
      className="command-target-indicator"
      aria-label={`Current ${formatCommandTargetValue(currentValue, mode)}, target ${formatCommandTargetValue(targetValue, mode)}`}
      data-current-load={currentValue}
      data-target-load={targetValue}
      data-committed-load={committedValue}
      data-scale-min={min}
      data-scale-max={max}
    >
      <div className="command-target-rail" aria-hidden="true">
        <span className="command-target-segment" style={{ left: `${leftPct}%`, width: `${widthPct}%` }} />
        <span className="command-target-marker current" style={{ left: `${currentPct}%` }} />
        <span className="command-target-marker target" style={{ left: `${targetPct}%` }} />
      </div>
      <div className="command-target-legend">
        <span>Current <strong>{formatCommandTargetValue(currentValue, mode)}</strong></span>
        <span>Target <strong>{formatCommandTargetValue(targetValue, mode)}</strong></span>
        {activeRamp && (
          <span>Ramp <strong>{formatCommandTargetValue(activeRamp.target_vusers, 'vusers')}</strong></span>
        )}
        {!activeRamp && showCommittedTarget && (
          <span>Committed <strong>{formatCommandTargetValue(committedValue, mode)}</strong></span>
        )}
      </div>
    </div>
  )
}
