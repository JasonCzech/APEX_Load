import { useId, useMemo } from 'react'
import { CartesianGrid, ComposedChart, Line, ReferenceArea, ReferenceLine, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'

import type { RcaChartRole, RcaChartSeries, RcaHypothesisChart } from '../../types/rca'
import { formatTimeOfDay } from '../../utils/dateTime'
import { chartTooltipContentStyle, chartTooltipLabelStyle } from '../chartTooltipTheme'
import { formatRcaDuration, formatRcaTime, RCA_THROUGHOUT_TEXT } from './rcaModel'

const roleColor: Record<RcaChartRole, string> = { symptom: 'var(--danger)', cause: 'var(--warning)', contradicting: 'var(--accent)', load: 'var(--text-muted)' }

const seriesTitle = (series: RcaChartSeries) => `${series.role_title}: ${series.title}${series.unit ? ` (${series.unit})` : ''}${series.extreme ? `, ${series.extreme} of each step` : ''}`

// seriesRange is the lowest and highest value drawn.
function seriesRange(series: RcaChartSeries): [number, number] | null {
  const values = series.values.filter((value): value is number => value !== null)
  return values.length ? [Math.min(...values), Math.max(...values)] : null
}

// axisStart is zero, unless what is drawn is a change that spans too little of its
// highest value to be read from there (Go reportChartPanel.scale).
function axisStart(series: RcaChartSeries): number {
  const [low, high] = seriesRange(series) || [0, 0]
  const span = high - low
  return series.onset && low > 0 && span > 0 && span < high * 0.25 ? low - span / 4 : Math.min(0, low)
}

// axisText says that a panel is not drawn from zero, where a change looks larger.
const axisText = (series: RcaChartSeries) => axisStart(series) > 0 ? `the axis starts at ${axisNumber(axisStart(series))}, not at 0` : ''

const axisNumber = (value: number) => value.toLocaleString(undefined, { maximumSignificantDigits: 5 })

function rangeText(series: RcaChartSeries): string {
  const range = seriesRange(series)
  if (!range) return ''
  const unit = series.unit ? ` ${series.unit}` : ''
  return range[0] === range[1] ? `, ${axisNumber(range[0])}${unit} throughout` : `, between ${axisNumber(range[0])} and ${axisNumber(range[1])}${unit}`
}

function SeriesPanel({ chart, series, syncId, last }: { chart: RcaHypothesisChart; series: RcaChartSeries; syncId: string; last: boolean }) {
  const start = Date.parse(chart.start)
  const rows = useMemo(() => series.values.map((value, i) => ({ t: start + i * chart.step_ms, value })), [chart.step_ms, series.values, start])
  const onset = series.onset && !series.changed_throughout ? Date.parse(series.onset) : NaN
  const uncertainty = series.onset_uncertainty_ms || 0
  // A value between two gaps has no line to be part of.
  const lone = (i: number) => rows[i]?.value != null && rows[i - 1]?.value == null && rows[i + 1]?.value == null
  return (
    <div className="rca-timeline-panel" role="img" aria-label={seriesTitle(series)}>
      <p className="rca-timeline-axis" aria-hidden="true">{seriesTitle(series)}{axisText(series) && `; ${axisText(series)}`}</p>
      <ResponsiveContainer width="100%" height={last ? 118 : 96}>
        <ComposedChart data={rows} syncId={syncId} margin={{ top: 6, right: 16, bottom: 4, left: 4 }} accessibilityLayer={false}>
          <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" />
          <XAxis dataKey="t" type="number" scale="time" domain={['dataMin', 'dataMax']} tickFormatter={(value: number) => formatTimeOfDay(value)} stroke="var(--text-muted)" fontSize={11} minTickGap={36} hide={!last} />
          <YAxis stroke="var(--text-muted)" fontSize={11} width={52} tickFormatter={axisNumber} domain={[axisStart(series), 'auto']} />
          {Number.isFinite(onset) && uncertainty > 0 && <ReferenceArea x1={onset - uncertainty} x2={onset + uncertainty} ifOverflow="hidden" fill="var(--accent)" fillOpacity={0.12} stroke="var(--accent)" strokeOpacity={0.35} strokeDasharray="2 3" />}
          {(chart.load_steps || []).map(step => <ReferenceLine key={step} x={Date.parse(step)} ifOverflow="hidden" stroke="var(--text-muted)" strokeDasharray="5 4" />)}
          {Number.isFinite(onset) && <ReferenceLine x={onset} ifOverflow="hidden" stroke={roleColor[series.role]} strokeWidth={1.5} />}
          <Line type={series.role === 'load' ? 'stepAfter' : 'linear'} dataKey="value" name={series.title} stroke={roleColor[series.role]} isAnimationActive={false}
            dot={({ cx, cy, index }: { cx?: number; cy?: number; index?: number }) => index !== undefined && lone(index) ? <circle key={index} cx={cx} cy={cy} r={2.5} fill={roleColor[series.role]} /> : <g key={index} />} />
          <Tooltip labelFormatter={value => formatRcaTime(Number(value))} contentStyle={chartTooltipContentStyle} labelStyle={chartTooltipLabelStyle} />
        </ComposedChart>
      </ResponsiveContainer>
    </div>
  )
}

// RcaEvidenceChart draws a hypothesis's cause against its symptom: one panel
// per series on a shared time axis, each with its onset and that onset's
// uncertainty, over the run's load steps. The list below says the same in text.
export default function RcaEvidenceChart({ chart }: { chart: RcaHypothesisChart }) {
  const syncId = useId()
  const steps = chart.load_steps || []
  const end = Date.parse(chart.start) + (Math.max(...chart.series.map(series => series.values.length)) - 1) * chart.step_ms
  return (
    <figure className="rca-timeline" aria-label="Cause against symptom">
      <h4>Cause against symptom</h4>
      {chart.series.map((series, i) => <SeriesPanel key={`${series.role}/${series.series || ''}`} chart={chart} series={series} syncId={syncId} last={i === chart.series.length - 1} />)}
      <figcaption>
        <ul className="rca-timeline-markers">
          {chart.series.map(series => (
            <li key={`${series.role}/${series.series || ''}`} data-role={series.role}>
              <span className="rca-marker" aria-hidden="true" />
              <strong>{series.role_title}:</strong> {series.title}{rangeText(series)}{axisText(series) && `; ${axisText(series)}`}
              {series.onset && <>{series.changed_throughout ? `; it ${RCA_THROUGHOUT_TEXT}` : '; it began to change at'} {formatRcaTime(series.onset)}{series.onset_uncertainty_ms ? <> ± {formatRcaDuration(series.onset_uncertainty_ms * 1e6)}</> : null}</>}
            </li>
          ))}
          {steps.length > 0 && <li data-role="phase"><span className="rca-marker" aria-hidden="true" />The load changed at {steps.map(formatRcaTime).join(', ')}</li>}
        </ul>
        <p className="run-report-muted">Always drawn from {formatRcaTime(chart.start)} to {formatRcaTime(end)}, whatever time window is chosen above.</p>
        {chart.sampled && <p className="run-report-muted">Sampled: this analysis kept only some points of each series. Analyze the run again to draw them in full.</p>}
      </figcaption>
    </figure>
  )
}
