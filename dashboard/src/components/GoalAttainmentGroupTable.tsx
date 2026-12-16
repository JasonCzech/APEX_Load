import type { RunArchiveGroupGoalAttainment } from '../types'

const tps = (value: number | undefined) => value === undefined || !Number.isFinite(value) ? '—' : value >= 100 ? value.toFixed(0) : value.toFixed(1)
const pct = (value: number | undefined) => value === undefined || !(value > 0) ? '—' : `${value.toFixed(1)}%`

/** Each targeted group's attainment as the archive judged it (the report's figures). */
export default function GoalAttainmentGroupTable({ groups, tolerancePct }: { groups: Record<string, RunArchiveGroupGoalAttainment> | undefined; tolerancePct: number }) {
  const names = Object.keys(groups ?? {}).sort((left, right) => left.localeCompare(right))
  if (!groups || names.length === 0) return null
  const attempted = names.some(name => groups[name].attempted_average_tps !== undefined)
  return (
    <div className="goal-comparison-table-wrap">
      <table className="goal-comparison-table" aria-label="Target vs. achieved throughput by group">
        <caption className="sr-only">Each group judged over 10 s windows, within ±{tolerancePct}% counting as on target</caption>
        <thead>
          <tr>
            <th scope="col">Group</th>
            <th scope="col">Target (TPS)</th>
            <th scope="col">Achieved (TPS)</th>
            {attempted && <th scope="col">Attempted (TPS)</th>}
            <th scope="col">Windows on target</th>
            <th scope="col">Over</th>
            <th scope="col">Under</th>
            <th scope="col">Peak over</th>
            <th scope="col">Worst short</th>
          </tr>
        </thead>
        <tbody>
          {names.map(name => {
            const group = groups[name]
            return (
              <tr key={name}>
                <th scope="row">{name}</th>
                <td>{tps(group.target_average_tps)}</td>
                <td>{tps(group.achieved_average_tps)}</td>
                {attempted && <td>{tps(group.attempted_average_tps)}</td>}
                <td>{group.within_windows} of {group.windows}</td>
                <td>{group.over_windows}</td>
                <td>{group.under_windows}</td>
                <td>{pct(group.peak_overshoot_pct)}</td>
                <td>{pct(group.worst_shortfall_pct)}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}
