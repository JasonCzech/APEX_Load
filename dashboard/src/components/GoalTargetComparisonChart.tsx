import { useId, useMemo, useState } from 'react'
import { Area, CartesianGrid, ComposedChart, Line, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import type { MetricsHistoryPoint } from '../types'
import SeriesChartExport, { type ExportSeries } from './SeriesChartExport'
import {
  buildGoalComparisonSeries,
  GOAL_WINDOW_SECONDS,
  goalComparisonGroups,
  type GoalComparisonPoint,
  type GoalComparisonScope,
  summarizeGoalComparison,
  summaryFromArchivedAttainment,
  type ArchivedGoalAttainment,
} from './goalTargetComparisonModel'
import { formatGapToTarget } from './goalThroughputModel'
import './GoalTargetComparisonChart.css'

interface Props {
  history: readonly MetricsHistoryPoint[]
  /** How far from the target a window may sit and count as on target, in percent. */
  tolerancePct: number
  /** Where the chart is shown, for export ids and test hooks. */
  surface: 'command-center' | 'run-report'
  height?: number
  /** Leave out the scope selector and table toggle (a compact verdict card). */
  compact?: boolean
  /** When the run's load clock started (epoch ms): elapsed time counts from it. */
  originMs?: number
  /**
   * The archive's judgement (a report): the summary tiles show it, run-wide
   * and per group, instead of judging the history the page holds.
   */
  archived?: ArchivedGoalAttainment & { by_group?: Record<string, ArchivedGoalAttainment> }
}

const formatTps = (value: number | undefined) => value === undefined || !Number.isFinite(value) ? '—' : value >= 100 ? value.toFixed(0) : value.toFixed(1)
const formatSecond = (second: number) => {
  const total = Math.max(0, Math.round(second))
  const minutes = Math.floor(total / 60)
  const seconds = total % 60
  return minutes >= 60 ? `${Math.floor(minutes / 60)}:${String(minutes % 60).padStart(2, '0')}:${String(seconds).padStart(2, '0')}` : `${minutes}:${String(seconds).padStart(2, '0')}`
}

/**
 * Target vs. achieved throughput for a goal or traffic-profile run: the
 * target staircase inside its tolerance band, the TPS the run passed (a
 * 10 s average, as the engine steers, or raw), the TPS it attempted when it
 * recorded failures, and its active VUsers on a second axis.
 */
export default function GoalTargetComparisonChart({ history, tolerancePct, surface, height = 280, compact = false, originMs, archived }: Props) {
  const groups = useMemo(() => goalComparisonGroups(history), [history])
  const [scope, setScope] = useState<GoalComparisonScope>('run')
  const [smoothed, setSmoothed] = useState(true)
  const [showVUsers, setShowVUsers] = useState(!compact)
  const [showTable, setShowTable] = useState(false)
  const scopeId = useId()
  const activeScope = scope !== 'run' && !groups.includes(scope) ? 'run' : scope

  const raw = useMemo(() => buildGoalComparisonSeries(history, activeScope, tolerancePct, undefined, originMs), [history, activeScope, tolerancePct, originMs])
  const series = useMemo(() => smoothed ? buildGoalComparisonSeries(history, activeScope, tolerancePct, GOAL_WINDOW_SECONDS, originMs) : raw, [history, activeScope, tolerancePct, smoothed, raw, originMs])
  const summary = useMemo(() => {
    const judged = archived ? summaryFromArchivedAttainment(activeScope === 'run' ? archived : archived.by_group?.[activeScope], tolerancePct) : undefined
    return judged ?? summarizeGoalComparison(raw.points, tolerancePct, raw.windowStartSecond)
  }, [archived, activeScope, raw, tolerancePct])
  const withVUsers = showVUsers && series.hasVUsers
  const title = 'Target vs. achieved throughput'
  const scopeLabel = activeScope === 'run' ? 'Whole run' : activeScope

  const exportSeries: ExportSeries[] = [
    { key: 'target', label: 'Target', unit: 'TPS' },
    { key: 'achieved', label: smoothed ? 'Achieved (10 s average)' : 'Achieved', unit: 'TPS' },
    ...(series.hasAttempted ? [{ key: 'attempted', label: 'Attempted', unit: 'TPS' }] : []),
    ...(withVUsers ? [{ key: 'vusers', label: 'Active VUsers' }] : []),
  ]

  if (!summary) {
    return (
      <section className="goal-comparison goal-comparison-empty" data-surface={surface} aria-label={title}>
        <p>No throughput has been measured against a target yet.</p>
      </section>
    )
  }

  const gap = formatGapToTarget(summary.gapPct)
  const standingTone = summary.standing === 'on' ? 'good' : summary.standing === 'over' ? 'warning' : 'danger'
  return (
    <section className="goal-comparison" data-surface={surface} data-scope={activeScope} aria-label={title}>
      <div className="goal-comparison-kpis" role="list" aria-label={`${title} summary`}>
        <div className="goal-comparison-kpi" role="listitem">
          <span>Achieved / target</span>
          <strong>{formatTps(summary.achievedAverage)} / {formatTps(summary.targetAverage)} TPS</strong>
        </div>
        <div className={`goal-comparison-kpi ${standingTone}`} role="listitem">
          <span>Standing</span>
          <strong>{gap ?? '—'}</strong>
        </div>
        <div className="goal-comparison-kpi" role="listitem">
          <span>Windows on target</span>
          <strong>{summary.withinWindows} of {summary.windows}</strong>
        </div>
        <div className={`goal-comparison-kpi ${summary.overWindows > 0 ? 'warning' : ''}`} role="listitem">
          <span>Over-target windows</span>
          <strong>{summary.overWindows}</strong>
        </div>
        {summary.attemptedAverage !== undefined && (
          <div className="goal-comparison-kpi" role="listitem">
            <span>Attempted (with failures)</span>
            <strong>{formatTps(summary.attemptedAverage)} TPS</strong>
          </div>
        )}
      </div>

      {!compact && (
        <div className="goal-comparison-controls">
          {groups.length > 0 && (
            <label htmlFor={scopeId}>
              Scope{' '}
              <select id={scopeId} value={activeScope} onChange={event => setScope(event.target.value)}>
                <option value="run">Whole run</option>
                {groups.map(group => <option key={group} value={group}>{group}</option>)}
              </select>
            </label>
          )}
          <label><input type="checkbox" checked={smoothed} onChange={event => setSmoothed(event.target.checked)} /> 10 s average</label>
          {series.hasVUsers && <label><input type="checkbox" checked={showVUsers} onChange={event => setShowVUsers(event.target.checked)} /> Active VUsers</label>}
          <button type="button" className="btn btn-secondary btn-sm" onClick={() => setShowTable(value => !value)}>{showTable ? 'Show chart' : 'Show table'}</button>
        </div>
      )}

      <SeriesChartExport<GoalComparisonPoint>
        id={`${surface}-goal-target-comparison${compact ? '-compact' : ''}`}
        title={title}
        rows={series.points}
        series={exportSeries}
        axes={[{ key: 'second', label: 'Elapsed (s)', value: row => Math.round(row.second) }]}
        context={{ scope: scopeLabel, tolerance_pct: tolerancePct }}
        note={`Within ±${tolerancePct}% of the target counts as on target, judged over ${GOAL_WINDOW_SECONDS} s windows.${series.hasAttempted ? ' Attempted throughput counts failed transactions too.' : ''}`}
      >
        {showTable ? (
          <div className="goal-comparison-table-wrap">
            <table className="goal-comparison-table">
              <caption className="sr-only">{title}, {scopeLabel}</caption>
              <thead>
                <tr>
                  <th scope="col">Elapsed</th>
                  <th scope="col">Target (TPS)</th>
                  <th scope="col">Achieved (TPS)</th>
                  {series.hasAttempted && <th scope="col">Attempted (TPS)</th>}
                  {withVUsers && <th scope="col">Active VUsers</th>}
                </tr>
              </thead>
              <tbody>
                {series.points.map((point, index) => (
                  <tr key={`${index}-${point.second}`}>
                    <th scope="row">{formatSecond(point.second)}</th>
                    <td>{formatTps(point.target)}</td>
                    <td>{formatTps(point.achieved)}</td>
                    {series.hasAttempted && <td>{formatTps(point.attempted)}</td>}
                    {withVUsers && <td>{point.vusers ?? '—'}</td>}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <ResponsiveContainer width="100%" height={height}>
            <ComposedChart data={series.points} margin={{ top: 8, right: withVUsers ? 4 : 12, left: 0, bottom: 4 }} accessibilityLayer={false}>
              <CartesianGrid stroke="var(--border)" strokeDasharray="3 3" vertical={false} />
              <XAxis dataKey="second" type="number" domain={['dataMin', 'dataMax']} tickFormatter={formatSecond} stroke="var(--text-muted)" fontSize={11} />
              <YAxis yAxisId="tps" stroke="var(--text-muted)" fontSize={11} width={44} allowDecimals />
              {withVUsers && <YAxis yAxisId="vusers" orientation="right" stroke="var(--text-muted)" fontSize={11} width={40} allowDecimals={false} />}
              <Tooltip
                labelFormatter={value => `Elapsed ${formatSecond(Number(value))}`}
                formatter={(value, name) => [typeof value === 'number' ? (name === 'Active VUsers' ? String(value) : `${formatTps(value)} TPS`) : '—', name]}
              />
              {withVUsers && <Area yAxisId="vusers" type="stepAfter" dataKey="vusers" name="Active VUsers" stroke="var(--text-muted)" fill="var(--text-muted)" fillOpacity={0.08} strokeWidth={1} isAnimationActive={false} />}
              {/* The tolerance band: a transparent floor with the band stacked on it. */}
              <Area yAxisId="tps" type="stepAfter" dataKey="bandLow" stackId="band" stroke="none" fill="transparent" legendType="none" tooltipType="none" isAnimationActive={false} />
              <Area yAxisId="tps" type="stepAfter" dataKey="bandSpan" stackId="band" stroke="none" fill="var(--success)" fillOpacity={0.14} name={`±${tolerancePct}% band`} tooltipType="none" isAnimationActive={false} />
              <Line yAxisId="tps" type="stepAfter" dataKey="target" name="Target" stroke="var(--text-secondary)" strokeWidth={1.75} strokeDasharray="5 3" dot={false} connectNulls isAnimationActive={false} />
              <Line yAxisId="tps" type="monotone" dataKey="achieved" name="Achieved" stroke="var(--accent)" strokeWidth={2} dot={false} isAnimationActive={false} />
              {series.hasAttempted && <Line yAxisId="tps" type="monotone" dataKey="attempted" name="Attempted" stroke="var(--warning)" strokeWidth={1.5} strokeDasharray="3 3" dot={false} isAnimationActive={false} />}
            </ComposedChart>
          </ResponsiveContainer>
        )}
      </SeriesChartExport>
    </section>
  )
}
