import type { GoalCalibrationProgress } from '../types/goals'
import { goalCalibrationProgressLabel } from './goalCalibrationModel'

const LOAD_STARTS = 'Load starts when calibration finishes.'

const STATE_TEXT: Record<GoalCalibrationProgress['state'], string> = {
  warming: 'Warming up',
  probing: 'Probing',
  reused: 'Reusing an earlier receipt',
  calibrated: 'Calibrated',
  deferred: 'Skipped',
}

/**
 * The Command Center's banner while a goal run calibrates its load before
 * starting: which group (i of n), the step, its rate, VUsers and length,
 * and that the load starts when calibration finishes. The run control
 * shelf's status line announces the same sentence, so this is not a live
 * region of its own.
 */
export default function GoalCalibrationBanner({ progress }: { progress: GoalCalibrationProgress }) {
  const facts: Array<[string, string]> = [
    ['Group', progress.groups > 1 ? `${progress.group} (${progress.index} of ${progress.groups})` : progress.group],
    ['Status', STATE_TEXT[progress.state] ?? progress.state],
  ]
  if (progress.state === 'probing') {
    facts.push(['Step', `${progress.step ?? 1} of 2`])
    if (progress.step_tps) facts.push(['Rate', `${progress.step_tps.toFixed(1)} TPS`])
    if (progress.step_vusers) facts.push(['VUsers', progress.step_vusers.toLocaleString('en-US')])
    if (progress.step_seconds) facts.push(['Step length', `About ${progress.step_seconds} s`])
  }
  return (
    <section className="command-calibration-banner" aria-label="Load calibration" data-testid="goal-calibration-banner" data-state={progress.state}>
      <div className="command-calibration-banner-heading">
        <strong>Calibrating load before the goal run</strong>
        <span>{LOAD_STARTS}</span>
      </div>
      {/* The heading already says when the load starts. */}
      <p>{goalCalibrationProgressLabel(progress).replace(LOAD_STARTS, '').trim()}</p>
      <dl className="command-calibration-banner-facts">
        {facts.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}
      </dl>
    </section>
  )
}
