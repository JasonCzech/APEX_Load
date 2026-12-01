import { useMemo } from 'react'
import {
  Area,
  AreaChart,
  Bar,
  BarChart,
  CartesianGrid,
  Line,
  LineChart,
  Rectangle,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import type { BarShapeProps } from 'recharts'

import { RunArchiveReport } from '../types'
import { chartTooltipContentStyle, chartTooltipLabelStyle } from './chartTooltipTheme'
import ExportableChart from './ExportableChart'
import { type ChartExportColumn } from './exportableChartUtils'
import { computeSlaMissPct, transactionChartSeriesPresentation } from './transactionChartSeries'

const ACCENT = 'var(--accent, #0f766e)'
const ACCENT_2 = 'var(--warning-text, #b45309)'
const GRID = 'var(--border)'
const INK = 'var(--text-primary)'

const tooltipStyle = chartTooltipContentStyle

interface ActionBar {
  name: string
  avg: number
  // True when this action's average is at or above the run-wide average, i.e.
  // it is one of the actions dragging the run's response time up.
  aboveRunAverage: boolean
}

const ACTION_BAR_RADIUS: [number, number, number, number] = [0, 3, 3, 0]

// Per-bar paint. recharts 3 still ships <Cell>, but its typings mark it for
// removal in v4; `shape` is the supported way to vary a bar's appearance per
// datum, and unlike <Cell> it is honoured for every rendered rectangle.
function actionBarFill(bar: ActionBar | undefined): string {
  return bar?.aboveRunAverage ? ACCENT_2 : ACCENT
}

function ActionBarShape({ payload, x, y, width, height }: BarShapeProps) {
  return (
    <Rectangle
      x={x}
      y={y}
      width={width}
      height={height}
      radius={ACTION_BAR_RADIUS}
      fill={actionBarFill(payload as ActionBar | undefined)}
    />
  )
}

// The chart's action limit; the exports draw the same busiest actions
// (Go reportActionLatencyLimit).
const ACTION_BAR_LIMIT = 20

// The busiest actions by transaction count (up to ACTION_BAR_LIMIT), drawn
// slowest-first, each flagged against the run-wide average response time so
// the chart can single out the offenders.
function actionEntries(report: RunArchiveReport, population: 'action' | 'transaction' | 'unknown' = 'action') {
  if (!report.metric_populations) return Object.entries(report.by_action || {})
  if (population === 'transaction') return Object.entries(report.by_transaction || {})
  if (population === 'unknown') return Object.entries(report.by_unknown || {})
  return Object.entries(report.by_request || {})
}

function buildActionBars(report: RunArchiveReport, population: 'action' | 'transaction' | 'unknown' = 'action'): ActionBar[] {
  const runAverage = (report.metric_populations ? report.metric_populations[population]?.avg_response_ms : report.overview?.avg_response_ms) ?? 0
  const entries = actionEntries(report, population)
  entries.sort((a, b) => b[1].transactions - a[1].transactions)
  return entries
    .slice(0, ACTION_BAR_LIMIT)
    .map(([name, stats]) => {
      const avg = round(stats.avg_response_ms)
      return { name, avg, aboveRunAverage: runAverage > 0 && avg >= round(runAverage) }
    })
    .sort((a, b) => b.avg - a.avg)
}

interface TimelinePoint {
  label: string
  tps: number
  target: number
  p95: number
  errorPct: number
  vusers: number
}

const timelineColumns: readonly ChartExportColumn<TimelinePoint>[] = [
  { key: 'time', label: 'Time', value: row => row.label },
  { key: 'tps', label: 'Actual TPS', value: row => row.tps },
  { key: 'target', label: 'Target TPS', value: row => row.target },
  { key: 'p95', label: 'P95 response time (ms)', value: row => row.p95 },
  { key: 'error_pct', label: 'Error rate (%)', value: row => row.errorPct },
  { key: 'vusers', label: 'Active VUsers', value: row => row.vusers },
]

const actionColumns: readonly ChartExportColumn<ActionBar>[] = [
  { key: 'action', label: 'Action', value: row => row.name },
  { key: 'avg_ms', label: 'Average response time (ms)', value: row => row.avg },
  { key: 'above_run_average', label: 'At or above run average', value: row => row.aboveRunAverage },
]

function clock(timestamp: string): string {
  const date = new Date(timestamp)
  if (Number.isNaN(date.getTime())) return ''
  return date.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })
}

interface Props {
  report: RunArchiveReport
  population?: 'action' | 'transaction' | 'unknown'
}

export default function ReportCharts({ report, population = 'action' }: Props) {
  const timeline = useMemo<TimelinePoint[]>(
    () =>
      (report.summary_timeline || []).map((point) => ({
        label: clock(point.timestamp),
        tps: round(point.tps),
        target: round(point.target_tps ?? 0),
        p95: round(point.p95_ms),
        errorPct: round(point.error_pct),
        vusers: point.active_vusers,
      })),
    [report.summary_timeline],
  )

  const hasTarget = useMemo(() => timeline.some((point) => point.target > 0), [timeline])

  const slaTimelineModel = useMemo(() => {
    const rawTimeline = report.summary_timeline || []
    let hasSlaData = false
    const txNameSet = new Set<string>()
    for (const point of rawTimeline) {
      if (typeof point.sla_eligible === 'number' && Number.isFinite(point.sla_eligible)
        && typeof point.sla_missed === 'number' && Number.isFinite(point.sla_missed)) {
        hasSlaData = true
      }
      for (const [fallbackName, tx] of Object.entries(point.transactions || {})) {
        const name = tx?.name?.trim() || fallbackName
        if (!name) continue
        if (typeof tx?.sla_eligible === 'number' && Number.isFinite(tx.sla_eligible)
          && typeof tx?.sla_missed === 'number' && Number.isFinite(tx.sla_missed)) {
          hasSlaData = true
          txNameSet.add(name)
        }
      }
    }
    if (!hasSlaData) return { rows: [], txNames: [] as string[], columns: [] as ChartExportColumn<Record<string, string | number | undefined>>[] }
    const txNames = Array.from(txNameSet).sort((a, b) => a.localeCompare(b)).slice(0, 12)
    const txDataKey = (name: string) => `tx_${encodeURIComponent(name)}`
    const rows = rawTimeline.map((point) => {
      const fleetPct = computeSlaMissPct(point.sla_eligible, point.sla_missed)
      const row: Record<string, string | number | undefined> = {
        label: clock(point.timestamp),
        slaMissPct: fleetPct !== undefined ? round(fleetPct) : undefined,
      }
      for (const txName of txNames) {
        const entry = point.transactions?.[txName] ?? Object.entries(point.transactions || {}).find(([, v]) => v?.name?.trim() === txName)?.[1]
        const txPct = entry ? computeSlaMissPct(entry.sla_eligible, entry.sla_missed) : undefined
        if (txPct !== undefined) {
          row[txDataKey(txName)] = round(txPct)
        }
      }
      return row
    })
    const columns: ChartExportColumn<Record<string, string | number | undefined>>[] = [
      { key: 'time', label: 'Time', value: row => row.label ?? '' },
      { key: 'sla_miss_pct', label: 'All SLA transactions (%)', value: row => row.slaMissPct ?? '' },
      ...txNames.map(txName => ({
        key: `tx_${txName}`,
        label: `${txName} SLA misses (%)`,
        value: (row: Record<string, string | number | undefined>) => row[txDataKey(txName)] ?? '',
      })),
    ]
    return { rows, txNames, columns, txDataKey }
  }, [report.summary_timeline])

  const actionBars = useMemo(() => buildActionBars(report, population), [report, population])
  const actionTotal = useMemo(() => actionEntries(report, population).length, [report, population])
  const runAverageMs = round((report.metric_populations ? report.metric_populations[population]?.avg_response_ms : report.overview?.avg_response_ms) ?? 0)
  const highlightsSlowActions = actionBars.some((bar) => bar.aboveRunAverage)

  const hasTimeline = timeline.length >= 2

  if (!hasTimeline && actionBars.length === 0) {
    return <p className="report-empty">No interval timeline or per-action data is available to chart for this run.</p>
  }

  return (
    <div className="report-charts">
      {hasTimeline && <p className="report-chart-note">{(report.metric_populations?.transaction?.transactions || 0) > 0 ? 'Interval charts show named transaction metrics.' : 'Legacy interval metrics have no identified named transaction population. They are separate from request / action totals.'}</p>}
      {hasTimeline && (
        <>
          <ExportableChart definitionId="report-throughput" title="Throughput (TPS)" description="Actual and configured target transactions per second over the archived run timeline." rows={timeline} columns={timelineColumns}>
            <ResponsiveContainer width="100%" height={220}>
              <LineChart data={timeline} margin={{ top: 8, right: 16, bottom: 4, left: 0 }}>
                <CartesianGrid stroke={GRID} strokeDasharray="4 4" />
                <XAxis dataKey="label" tick={{ fontSize: 11, fill: INK }} stroke={GRID} minTickGap={32} />
                <YAxis tick={{ fontSize: 11, fill: INK }} stroke={GRID} width={48} />
                <Tooltip contentStyle={tooltipStyle} labelStyle={chartTooltipLabelStyle} />
                <Line type="monotone" dataKey="tps" name="Actual TPS" stroke={ACCENT} strokeWidth={2} dot={false} isAnimationActive={false} />
                {hasTarget && (
                  <Line type="monotone" dataKey="target" name="Target TPS" stroke={ACCENT_2} strokeWidth={2} strokeDasharray="5 4" dot={false} isAnimationActive={false} />
                )}
              </LineChart>
            </ResponsiveContainer>
          </ExportableChart>

          <ExportableChart definitionId="report-p95-response-time" title="Response time (P95, ms)" description="Ninety-fifth percentile response time in milliseconds over the archived run timeline." rows={timeline} columns={timelineColumns}>
            <ResponsiveContainer width="100%" height={220}>
              <AreaChart data={timeline} margin={{ top: 8, right: 16, bottom: 4, left: 0 }}>
                <CartesianGrid stroke={GRID} strokeDasharray="4 4" />
                <XAxis dataKey="label" tick={{ fontSize: 11, fill: INK }} stroke={GRID} minTickGap={32} />
                <YAxis tick={{ fontSize: 11, fill: INK }} stroke={GRID} width={48} />
                <Tooltip contentStyle={tooltipStyle} labelStyle={chartTooltipLabelStyle} />
                <Area type="monotone" dataKey="p95" name="p95 latency" stroke={ACCENT} fill={ACCENT} fillOpacity={0.15} strokeWidth={2} isAnimationActive={false} />
              </AreaChart>
            </ResponsiveContainer>
          </ExportableChart>

          <ExportableChart definitionId="report-error-rate" title="Error rate (%)" description="Error percentage reported in archived intervals; population availability is stated above." rows={timeline} columns={timelineColumns}>
            <ResponsiveContainer width="100%" height={220}>
              <LineChart data={timeline} margin={{ top: 8, right: 16, bottom: 4, left: 0 }}>
                <CartesianGrid stroke={GRID} strokeDasharray="4 4" />
                <XAxis dataKey="label" tick={{ fontSize: 11, fill: INK }} stroke={GRID} minTickGap={32} />
                <YAxis tick={{ fontSize: 11, fill: INK }} stroke={GRID} width={48} />
                <Tooltip contentStyle={tooltipStyle} labelStyle={chartTooltipLabelStyle} />
                <Line type="monotone" dataKey="errorPct" name="Error rate (%)" stroke={ACCENT_2} strokeWidth={2} dot={false} isAnimationActive={false} />
              </LineChart>
            </ResponsiveContainer>
          </ExportableChart>

          {slaTimelineModel.rows.length >= 2 && (
            <ExportableChart definitionId="report-sla-misses" title="SLA misses (%)" description="Share of eligible successful transactions exceeding their response-time SLA target over time." rows={slaTimelineModel.rows} columns={slaTimelineModel.columns}>
              <ResponsiveContainer width="100%" height={220}>
                <LineChart data={slaTimelineModel.rows} margin={{ top: 8, right: 16, bottom: 4, left: 0 }}>
                  <CartesianGrid stroke={GRID} strokeDasharray="4 4" />
                  <XAxis dataKey="label" tick={{ fontSize: 11, fill: INK }} stroke={GRID} minTickGap={32} />
                  <YAxis tick={{ fontSize: 11, fill: INK }} stroke={GRID} width={48} domain={[0, 100]} />
                  <Tooltip contentStyle={tooltipStyle} labelStyle={chartTooltipLabelStyle} />
                  <Line type="monotone" dataKey="slaMissPct" name="All SLA transactions" stroke={INK} strokeWidth={2} dot={false} isAnimationActive={false} />
                  {slaTimelineModel.txNames.map((txName) => {
                    const presentation = transactionChartSeriesPresentation(txName)
                    return (
                      <Line
                        key={txName}
                        type="monotone"
                        dataKey={slaTimelineModel.txDataKey!(txName)}
                        name={txName}
                        stroke={presentation.color}
                        strokeDasharray={presentation.strokeDasharray}
                        strokeWidth={2}
                        dot={false}
                        isAnimationActive={false}
                      />
                    )
                  })}
                </LineChart>
              </ResponsiveContainer>
            </ExportableChart>
          )}

          <ExportableChart definitionId="report-active-vusers" title="Active VUsers" description="Active virtual users over the archived run timeline." rows={timeline} columns={timelineColumns}>
            <ResponsiveContainer width="100%" height={220}>
              <AreaChart data={timeline} margin={{ top: 8, right: 16, bottom: 4, left: 0 }}>
                <CartesianGrid stroke={GRID} strokeDasharray="4 4" />
                <XAxis dataKey="label" tick={{ fontSize: 11, fill: INK }} stroke={GRID} minTickGap={32} />
                <YAxis tick={{ fontSize: 11, fill: INK }} stroke={GRID} width={48} />
                <Tooltip contentStyle={tooltipStyle} labelStyle={chartTooltipLabelStyle} />
                <Area type="monotone" dataKey="vusers" name="Active VUsers" stroke={ACCENT} fill={ACCENT} fillOpacity={0.15} strokeWidth={2} isAnimationActive={false} />
              </AreaChart>
            </ResponsiveContainer>
          </ExportableChart>
        </>
      )}

      {actionBars.length > 0 && (
        <ExportableChart
          definitionId="report-action-response-time"
          title="Average response time by action (ms)"
          description="Average response time by action, with actions at or above the run average highlighted."
          rows={actionBars}
          columns={actionColumns}
          note={[
            actionTotal > actionBars.length ? `The ${actionBars.length.toLocaleString()} busiest of ${actionTotal.toLocaleString()} actions; the Action summary lists them all.` : '',
            highlightsSlowActions ? `Highlighted bars are at or above the run average of ${runAverageMs} ms.` : '',
          ].filter(Boolean).join(' ') || undefined}
        >
          <ResponsiveContainer width="100%" height={Math.max(160, actionBars.length * 34 + 24)}>
            <BarChart data={actionBars} layout="vertical" margin={{ top: 8, right: 32, bottom: 4, left: 8 }}>
              <CartesianGrid stroke={GRID} strokeDasharray="4 4" horizontal={false} />
              <XAxis type="number" tick={{ fontSize: 11, fill: INK }} stroke={GRID} />
              <YAxis type="category" dataKey="name" width={150} tick={{ fontSize: 11, fill: INK }} stroke={GRID} />
              <Tooltip contentStyle={tooltipStyle} />
              <Bar dataKey="avg" name="Avg ms" radius={ACTION_BAR_RADIUS} fill={ACCENT} shape={ActionBarShape} isAnimationActive={false} />
            </BarChart>
          </ResponsiveContainer>
        </ExportableChart>
      )}
    </div>
  )
}

function round(value: number): number {
  return Math.round((value + Number.EPSILON) * 10) / 10
}
