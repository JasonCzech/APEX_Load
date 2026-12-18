import { useId, useMemo, useState } from 'react'
import { Area, CartesianGrid, ComposedChart, Legend, Line, ReferenceArea, ResponsiveContainer, Tooltip, XAxis, YAxis, type MouseHandlerDataParam } from 'recharts'
import type { MetricsHistoryPoint } from '../types'
import type { GoalCalibrationConfig } from '../types/goals'
import SeriesChartExport, { type ExportSeries } from './SeriesChartExport'
import {
  buildGoalComparisonSeries,
  formatGoalSpan,
  GOAL_WINDOW_SECONDS,
  goalCalibrationChip,
  goalComparisonGroups,
  goalSeriesSpanSeconds,
  type ArchivedGoalAttainment,
  type GoalComparisonPoint,
  type GoalComparisonScope,
  type GoalComparisonWindow,
  type GoalStanding,
  type GoalWindowAnchor,
  summarizeGoalSeries,
  summaryFromArchivedAttainment,
} from './goalTargetComparisonModel'
import { formatGapToTarget } from './goalThroughputModel'
import './GoalTargetComparisonChart.css'

interface Props {
  history: readonly MetricsHistoryPoint[]
  /** How far from the target a window may sit and count as on target, in percent. */
  tolerancePct: number
  /** Where the chart is shown, for export ids and test hooks. */
  surface: 'command-center' | 'graph-wall' | 'run-report'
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
  /**
   * What span the history covers, as the page's filters set it ("Window
   * 0:02:00–0:05:00 from run start"). Unset: the whole run, or the span a
   * trimmed history still holds.
   */
  intervalLabel?: string
  /** Where windows start: the first target (the archive's rule) or the run start (live). */
  windowAnchor?: GoalWindowAnchor
  /** The history has dropped its oldest points: the span is labelled, and the first window is not judged. */
  historyTrimmed?: boolean
  /** The history is a sampled selection of the run's intervals. */
  sampled?: boolean
  /**
   * The run's calibration (its receipts): a chip says whether and how the
   * load was calibrated. null: the run has none. Unset: not shown.
   */
  calibration?: GoalCalibrationConfig | null
  /**
   * The run's group names: the chip leaves out receipts of groups the run no
   * longer has. Unset: every receipt counts.
   */
  calibrationGroupNames?: readonly string[]
  /** Dragging across the chart selects that span (elapsed ms from originMs). */
  onSelectWindow?: (span: { from: number; to: number }) => void
  /** A link to the full card (the verdict card opens the Performance card). */
  onOpenDetails?: () => void
  openDetailsLabel?: string
}

const formatTps = (value: number | undefined) => value === undefined || !Number.isFinite(value) ? '—' : value >= 100 ? value.toFixed(0) : value.toFixed(1)
const formatSecond = (second: number) => {
  const sign = second < -0.5 ? '−' : ''
  const total = Math.abs(Math.round(second))
  const minutes = Math.floor(total / 60)
  const seconds = total % 60
  const text = minutes >= 60 ? `${Math.floor(minutes / 60)}:${String(minutes % 60).padStart(2, '0')}:${String(seconds).padStart(2, '0')}` : `${minutes}:${String(seconds).padStart(2, '0')}`
  return `${sign}${text}`
}
const STANDING_TEXT: Record<GoalStanding, string> = { on: 'On target', over: 'Over', under: 'Under' }

/** Off-target windows as bands: adjacent windows with the same standing join. */
function offTargetBands(windows: readonly GoalComparisonWindow[], lastSecond: number | undefined): Array<{ start: number; end: number; standing: GoalStanding }> {
  const bands: Array<{ start: number; end: number; standing: GoalStanding }> = []
  for (const window of windows) {
    if (window.standing === 'on') continue
    const end = lastSecond === undefined ? window.endSecond : Math.min(window.endSecond, Math.max(window.startSecond, lastSecond))
    const last = bands[bands.length - 1]
    if (last && last.standing === window.standing && Math.abs(last.end - window.startSecond) < 1e-6) last.end = end
    else bands.push({ start: window.startSecond, end, standing: window.standing })
  }
  return bands
}

/**
 * Target vs. achieved throughput for a goal or traffic-profile run: the
 * target staircase inside its tolerance band, the TPS the run passed (a
 * 10 s average, as the engine steers, or raw), the TPS it attempted when it
 * recorded failures, and its active VUsers on a second axis. Windows over or
 * under the band are shaded; the table view lists the same rows.
 */
export default function GoalTargetComparisonChart({
  history,
  tolerancePct,
  surface,
  height = 280,
  compact = false,
  originMs,
  archived,
  intervalLabel,
  windowAnchor = 'first-target',
  historyTrimmed = false,
  sampled = false,
  calibration,
  calibrationGroupNames,
  onSelectWindow,
  onOpenDetails,
  openDetailsLabel = 'Open in Performance',
}: Props) {
  const groups = useMemo(() => goalComparisonGroups(history), [history])
  const [scope, setScope] = useState<GoalComparisonScope>('run')
  const [smoothed, setSmoothed] = useState(true)
  const [showVUsers, setShowVUsers] = useState(!compact)
  const [showTable, setShowTable] = useState(false)
  const [drag, setDrag] = useState<{ start: number; end: number } | null>(null)
  const scopeId = useId()
  const activeScope = scope !== 'run' && !groups.includes(scope) ? 'run' : scope

  const options = useMemo(() => ({ windowAnchor, trimmed: historyTrimmed }), [historyTrimmed, windowAnchor])
  const raw = useMemo(() => buildGoalComparisonSeries(history, activeScope, tolerancePct, undefined, originMs, options), [history, activeScope, tolerancePct, originMs, options])
  const series = useMemo(() => smoothed ? buildGoalComparisonSeries(history, activeScope, tolerancePct, GOAL_WINDOW_SECONDS, originMs, options) : raw, [history, activeScope, tolerancePct, smoothed, raw, originMs, options])
  const summary = useMemo(() => {
    const judged = archived ? summaryFromArchivedAttainment(activeScope === 'run' ? archived : archived.by_group?.[activeScope], tolerancePct) : undefined
    return judged ?? summarizeGoalSeries(raw, tolerancePct)
  }, [archived, activeScope, raw, tolerancePct])
  const chip = calibration === undefined ? undefined : goalCalibrationChip(calibration, activeScope, calibrationGroupNames)
  const withVUsers = showVUsers && series.hasVUsers
  const title = 'Target vs. achieved throughput'
  const groupLabel = activeScope === 'run' ? 'All groups' : activeScope
  const spanLabel = intervalLabel ?? (historyTrimmed ? `Last ${formatGoalSpan(goalSeriesSpanSeconds(series))}` : 'Whole run')
  const lastSecond = series.points.length ? series.points[series.points.length - 1].second : undefined
  const bands = useMemo(() => offTargetBands(raw.windows, lastSecond), [raw.windows, lastSecond])
  const selectable = Boolean(onSelectWindow) && !showTable

  const exportSeries: ExportSeries[] = [
    { key: 'target', label: 'Target', unit: 'TPS' },
    { key: 'achieved', label: smoothed ? 'Achieved (10 s average)' : 'Achieved', unit: 'TPS' },
    ...(series.hasAttempted ? [{ key: 'attempted', label: 'Attempted', unit: 'TPS' }] : []),
    ...(withVUsers ? [{ key: 'vusers', label: 'Active VUsers' }] : []),
  ]

  if (!summary) {
    return (
      <section className="goal-comparison goal-comparison-empty" data-surface={surface} aria-label={title}>
        <p>{intervalLabel ? `No throughput was measured against a target in this window (${intervalLabel}).` : 'No throughput has been measured against a target yet.'}</p>
      </section>
    )
  }

  const secondAt = (event: MouseHandlerDataParam | undefined): number | undefined => {
    const index = Number(event?.activeTooltipIndex)
    const fromIndex = Number.isInteger(index) ? series.points[index]?.second : undefined
    if (fromIndex !== undefined) return fromIndex
    const label = Number(event?.activeLabel)
    return Number.isFinite(label) ? label : undefined
  }
  const finishDrag = () => {
    if (drag && onSelectWindow && Math.abs(drag.end - drag.start) >= 1) {
      onSelectWindow({ from: Math.round(Math.min(drag.start, drag.end) * 1000), to: Math.round(Math.max(drag.start, drag.end) * 1000) })
    }
    setDrag(null)
  }

  const gap = formatGapToTarget(summary.gapPct)
  const standingTone = summary.standing === 'on' ? 'good' : summary.standing === 'over' ? 'warning' : 'danger'
  const offTarget = summary.overWindows + summary.underWindows
  const notes = [
    `Within ±${tolerancePct}% of the target counts as on target, judged over ${GOAL_WINDOW_SECONDS} s windows; windows over the band are shaded amber and windows under it red, and a stage with a target of 0 is not judged.`,
    series.hasAttempted ? 'Attempted throughput counts failed transactions too.' : '',
    sampled ? `Sampled: the chart draws a selection of the run's intervals, and its ${GOAL_WINDOW_SECONDS} s average weights each point by the time it stands for. The figures above count every interval.` : '',
    historyTrimmed ? `This page keeps the newest points only: the figures cover the last ${formatGoalSpan(goalSeriesSpanSeconds(series))}.` : '',
  ].filter(Boolean)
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
        <div className={`goal-comparison-kpi ${offTarget > 0 ? 'warning' : ''}`} role="listitem">
          <span>Off-target windows</span>
          <strong>{summary.overWindows} over · {summary.underWindows} under</strong>
        </div>
        {summary.attemptedAverage !== undefined && (
          <div className="goal-comparison-kpi" role="listitem">
            <span>Attempted (with failures)</span>
            <strong>{formatTps(summary.attemptedAverage)} TPS</strong>
          </div>
        )}
      </div>

      <div className="goal-comparison-meta">
        <span className="goal-comparison-scope" data-testid="goal-comparison-scope">{spanLabel}{activeScope !== 'run' ? ` · ${activeScope}` : ''}</span>
        {chip && (
          <span className={`goal-comparison-chip ${chip.tone}`} title={chip.detail} data-testid="goal-calibration-chip">
            {chip.label}<span className="sr-only">. {chip.detail}</span>
          </span>
        )}
        {sampled && <span className="goal-comparison-chip neutral">Sampled</span>}
        {onOpenDetails && <button type="button" className="btn btn-ghost btn-sm" onClick={onOpenDetails}>{openDetailsLabel}</button>}
      </div>

      {!compact && (
        <div className="goal-comparison-controls">
          {groups.length > 0 && (
            <label htmlFor={scopeId}>
              Scope{' '}
              <select id={scopeId} value={activeScope} onChange={event => setScope(event.target.value)}>
                <option value="run">All groups</option>
                {groups.map(group => <option key={group} value={group}>{group}</option>)}
              </select>
            </label>
          )}
          <label><input type="checkbox" checked={smoothed} onChange={event => setSmoothed(event.target.checked)} /> 10 s average</label>
          {series.hasVUsers && <label><input type="checkbox" checked={showVUsers} onChange={event => setShowVUsers(event.target.checked)} /> Active VUsers</label>}
          <button type="button" className="btn btn-secondary btn-sm" aria-pressed={showTable} onClick={() => setShowTable(value => !value)}>{showTable ? 'Show chart' : 'Show table'}</button>
          {onSelectWindow && <span className="goal-comparison-hint">Drag across the chart to select that time window for the report.</span>}
        </div>
      )}

      <SeriesChartExport<GoalComparisonPoint>
        id={`${surface}-goal-target-comparison${compact ? '-compact' : ''}`}
        title={title}
        rows={series.points}
        series={exportSeries}
        axes={[
          { key: 'second', label: 'Elapsed (s)', value: row => Math.round(row.second) },
          { key: 'window', label: 'Window', value: row => row.windowStanding ? STANDING_TEXT[row.windowStanding] : undefined },
        ]}
        context={{ scope: `${groupLabel} · ${spanLabel}`, tolerance_pct: tolerancePct, sampled: sampled || undefined, calibration: chip?.label }}
        note={notes.join(' ')}
      >
        {showTable ? (
          // Focusable, so a keyboard user can scroll a table wider or longer than its card.
          <div className="goal-comparison-table-wrap" role="region" tabIndex={0} aria-label={`${title} table, ${groupLabel}, ${spanLabel}`}>
            <table className="goal-comparison-table">
              <caption className="sr-only">{title}, {groupLabel}, {spanLabel}</caption>
              <thead>
                <tr>
                  <th scope="col">Elapsed</th>
                  <th scope="col">Target (TPS)</th>
                  <th scope="col">{smoothed ? 'Achieved, 10 s average (TPS)' : 'Achieved (TPS)'}</th>
                  {series.hasAttempted && <th scope="col">Attempted (TPS)</th>}
                  {withVUsers && <th scope="col">Active VUsers</th>}
                  <th scope="col">Window</th>
                </tr>
              </thead>
              <tbody>
                {series.points.map((point, index) => (
                  <tr key={`${index}-${point.second}`} data-standing={point.windowStanding}>
                    <th scope="row">{formatSecond(point.second)}</th>
                    <td>{formatTps(point.target)}</td>
                    <td>{formatTps(point.achieved)}</td>
                    {series.hasAttempted && <td>{formatTps(point.attempted)}</td>}
                    {withVUsers && <td>{point.vusers ?? '—'}</td>}
                    <td>{point.windowStanding ? STANDING_TEXT[point.windowStanding] : '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <div className={selectable ? 'goal-comparison-chart selectable' : 'goal-comparison-chart'}>
            <ResponsiveContainer width="100%" height={height}>
              <ComposedChart
                data={series.points}
                margin={{ top: 32, right: withVUsers ? 4 : 12, left: 0, bottom: 4 }}
                accessibilityLayer={false}
                onMouseDown={selectable ? event => { const second = secondAt(event); if (second !== undefined) setDrag({ start: second, end: second }) } : undefined}
                onMouseMove={selectable ? event => { if (!drag) return; const second = secondAt(event); if (second !== undefined) setDrag({ ...drag, end: second }) } : undefined}
                onMouseUp={selectable ? finishDrag : undefined}
                onMouseLeave={selectable ? () => setDrag(null) : undefined}
              >
                <CartesianGrid stroke="var(--border)" strokeDasharray="3 3" vertical={false} />
                <XAxis dataKey="second" type="number" domain={['dataMin', 'dataMax']} tickFormatter={formatSecond} stroke="var(--text-muted)" fontSize={11} />
                <YAxis yAxisId="tps" stroke="var(--text-muted)" fontSize={11} width={44} allowDecimals />
                {withVUsers && <YAxis yAxisId="vusers" orientation="right" stroke="var(--text-muted)" fontSize={11} width={40} allowDecimals={false} />}
                <Legend verticalAlign="top" align="left" height={28} iconType="plainline" wrapperStyle={{ fontSize: 11, paddingBottom: 4 }} />
                <Tooltip
                  labelFormatter={value => `Elapsed ${formatSecond(Number(value))}`}
                  formatter={(value, name) => [typeof value === 'number' ? (name === 'Active VUsers' ? String(value) : `${formatTps(value)} TPS`) : '—', name]}
                />
                {bands.map(band => (
                  <ReferenceArea
                    key={`${band.standing}-${band.start}`}
                    yAxisId="tps"
                    x1={band.start}
                    x2={band.end}
                    fill={band.standing === 'under' ? 'var(--danger)' : 'var(--warning)'}
                    fillOpacity={0.1}
                    strokeOpacity={0}
                    ifOverflow="hidden"
                  />
                ))}
                {withVUsers && <Area yAxisId="vusers" type="stepAfter" dataKey="vusers" name="Active VUsers" stroke="var(--text-muted)" fill="var(--text-muted)" fillOpacity={0.08} strokeWidth={1} isAnimationActive={false} />}
                {/* The tolerance band: a transparent floor with the band stacked on it. */}
                <Area yAxisId="tps" type="stepAfter" dataKey="bandLow" stackId="band" stroke="none" fill="transparent" legendType="none" tooltipType="none" isAnimationActive={false} />
                <Area yAxisId="tps" type="stepAfter" dataKey="bandSpan" stackId="band" stroke="none" fill="var(--success)" fillOpacity={0.14} name={`±${tolerancePct}% band`} tooltipType="none" isAnimationActive={false} />
                {/* Stepped, and broken where the run had no target: a 0 TPS stage drops to 0, never bridged. */}
                <Line yAxisId="tps" type="stepAfter" dataKey="target" name="Target" stroke="var(--text-secondary)" strokeWidth={1.75} strokeDasharray="5 3" dot={false} connectNulls={false} isAnimationActive={false} />
                <Line yAxisId="tps" type="monotone" dataKey="achieved" name="Achieved" stroke="var(--accent)" strokeWidth={2} dot={false} isAnimationActive={false} />
                {series.hasAttempted && <Line yAxisId="tps" type="monotone" dataKey="attempted" name="Attempted" stroke="var(--warning)" strokeWidth={1.5} strokeDasharray="3 3" dot={false} isAnimationActive={false} />}
                {drag && drag.start !== drag.end && (
                  <ReferenceArea yAxisId="tps" x1={Math.min(drag.start, drag.end)} x2={Math.max(drag.start, drag.end)} fill="var(--accent)" fillOpacity={0.12} strokeOpacity={0.3} />
                )}
              </ComposedChart>
            </ResponsiveContainer>
          </div>
        )}
      </SeriesChartExport>
    </section>
  )
}
