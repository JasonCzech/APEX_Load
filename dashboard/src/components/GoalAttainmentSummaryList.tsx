import type { TestGoalAttainmentSummary } from '../types'

const tps = (value: number | undefined) => value === undefined || !Number.isFinite(value) ? '—' : `${value >= 100 ? value.toFixed(0) : value.toFixed(1)} TPS`

/**
 * A finished goal run's attainment for a results list's details: target and
 * achieved averages, attempted when it recorded failures, and the 10 s
 * windows on target. Nothing when the run has none.
 */
export default function GoalAttainmentSummaryList({ attainment }: { attainment?: TestGoalAttainmentSummary }) {
  if (!attainment || !(attainment.windows > 0)) return null
  return (
    <dl className="settings-help-kv" aria-label="Throughput goal" data-testid="results-goal-attainment">
      <div><dt>Target average</dt><dd>{tps(attainment.target_average_tps)}</dd></div>
      <div><dt>Achieved average</dt><dd>{tps(attainment.achieved_average_tps)} passed</dd></div>
      {attainment.attempted_average_tps !== undefined && (
        <div><dt>Attempted average</dt><dd>{tps(attainment.attempted_average_tps)} passed and failed</dd></div>
      )}
      <div>
        <dt>Windows on target</dt>
        <dd>
          {attainment.within_windows.toLocaleString('en-US')} of {attainment.windows.toLocaleString('en-US')} {attainment.window_seconds || 10} s windows within ±{attainment.tolerance_pct || 10}%
          {attainment.over_windows + attainment.under_windows > 0 ? ` (${attainment.over_windows.toLocaleString('en-US')} over, ${attainment.under_windows.toLocaleString('en-US')} under)` : ''}
        </dd>
      </div>
    </dl>
  )
}
