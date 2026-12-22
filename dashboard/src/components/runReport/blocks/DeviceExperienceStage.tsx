import type { DeviceExperienceChart } from '../../../types'
import { isolatedPoints, linePath, niceCeil, round } from '../charts/chartGeometry'
import '../charts/charts.css'
import { deviceExperience, msValue, zoneName, type DeviceExperienceBlockView } from './deviceExperience'
import type { BlockContext } from './types'

const WIDTH = 640
const HEIGHT = 180
// The right margin holds the VUsers axis label ("12,500 VUsers").
const MARGIN = { left: 60, right: 90, top: 12, bottom: 22 }

/**
 * A chart's start or end time in the viewer's zone, naming it as the
 * server's device charts and both Devices tables do: the IANA zone, or UTC
 * (an abbreviation would differ between the browser and the server).
 */
function axisClock(ms: number, timeZone: string): string {
  const zone = zoneName(timeZone)
  const parts = new Intl.DateTimeFormat('en-US', { timeZone: zone, hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' }).formatToParts(new Date(ms))
  const part = (type: string) => parts.find(item => item.type === type)?.value ?? ''
  return `${part('hour')}:${part('minute')}:${part('second')} ${zone}`
}

/** A step line: each value holds to the next point, then moves to it; a gap breaks it. */
function stepPath(points: ReadonlyArray<readonly [number, number | null]>): string {
  let path = ''
  let previous: number | null = null
  for (const [x, y] of points) {
    if (y === null || !Number.isFinite(y)) { previous = null; continue }
    path += previous === null ? `M${round(x)} ${round(y)}` : `L${round(x)} ${round(previous)}L${round(x)} ${round(y)}`
    previous = y
  }
  return path
}

/**
 * One device's slowest UI time per stretch of the run (left axis) against
 * the active VUsers (right axis, a step line, drawn under the UI time), as
 * the server's section draws it (with one axis there, the VUsers scaled to
 * 90% of it); drawn at a fixed width for
 * capture. A stretch with no step is a gap, never 0 ms. Like the server's,
 * a chart whose UI time never rose above 0 is not drawn, and the VUsers only
 * when they did.
 */
export function DeviceExperienceChartFigure({ chart, timeZone }: { chart: DeviceExperienceChart; timeZone: string }) {
  const points = chart.points.map(point => ({ t: Date.parse(point.at), ui: typeof point.ui_max_ms === 'number' ? point.ui_max_ms : null, vusers: typeof point.active_vusers === 'number' ? point.active_vusers : null }))
  const peakUI = Math.max(0, ...points.map(point => point.ui ?? 0))
  if (points.length < 2 || peakUI <= 0) return null
  const t0 = points[0].t
  const t1 = points[points.length - 1].t
  const span = t1 > t0 ? t1 - t0 : 1
  const plotWidth = WIDTH - MARGIN.left - MARGIN.right
  const plotHeight = HEIGHT - MARGIN.top - MARGIN.bottom
  const base = MARGIN.top + plotHeight
  const maxUI = niceCeil(peakUI)
  const peakVUsers = Math.max(0, ...points.map(point => point.vusers ?? 0))
  const hasVUsers = peakVUsers > 0
  const maxVUsers = niceCeil(peakVUsers)
  const x = (t: number) => MARGIN.left + ((t - t0) / span) * plotWidth
  const yUI = (value: number) => MARGIN.top + (1 - value / maxUI) * plotHeight
  const yVU = (value: number) => MARGIN.top + (1 - value / maxVUsers) * plotHeight
  const ui = points.map(point => [x(point.t), point.ui === null ? null : yUI(point.ui)] as const)
  const vusers = points.map(point => [x(point.t), point.vusers === null ? null : yVU(point.vusers)] as const)
  const title = `UI time against active VUsers: ${chart.device}`
  const description = `${title}. Slowest UI time per stretch of the run, highest ${msValue(peakUI)} ms${hasVUsers ? `, against at most ${peakVUsers.toLocaleString('en-US')} active VUsers` : ''}; a stretch with no step is a gap.`
  return (
    <figure className="rr-chart-card">
      <svg width={WIDTH} height={HEIGHT} role="img" aria-label={description} data-title={title} className="rr-chart-svg">
        {hasVUsers && <path className="rr-payload-line rr-payload-response" d={stepPath(vusers)} fill="none" strokeWidth="1.5" strokeDasharray="5 3" />}
        <path className="rr-payload-line rr-payload-request" d={linePath(ui)} fill="none" strokeWidth="2" />
        {isolatedPoints(ui).map(([cx, cy]) => <circle key={cx} className="rr-payload-dot rr-payload-request" cx={round(cx)} cy={round(cy)} r="2.5" />)}
        <line className="rr-chart-axis" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={base} y2={base} />
        <text className="rr-chart-tick" x={MARGIN.left - 6} y={MARGIN.top + 8} textAnchor="end">{msValue(maxUI)} ms</text>
        <text className="rr-chart-tick" x={MARGIN.left - 6} y={base} textAnchor="end">0</text>
        {hasVUsers && <text className="rr-chart-tick" x={WIDTH - 4} y={MARGIN.top + 8} textAnchor="end">{maxVUsers.toLocaleString('en-US')} VUsers</text>}
        <text className="rr-chart-tick" x={MARGIN.left} y={base + 15}>{axisClock(t0, timeZone)}</text>
        <text className="rr-chart-tick" x={MARGIN.left + plotWidth} y={base + 15} textAnchor="end">{axisClock(t1, timeZone)}</text>
      </svg>
      <ul className="rr-chart-legend" aria-hidden="true">
        <li><span className="rr-chart-swatch rr-payload-request" />Slowest UI time (ms, left axis)</li>
        {hasVUsers && <li><span className="rr-chart-swatch rr-payload-response" />Active VUsers (right axis)</li>}
      </ul>
    </figure>
  )
}

/** The card's charts on the stage, one per device the server drew. */
export default function DeviceExperienceStage({ ctx }: { ctx: BlockContext; view: DeviceExperienceBlockView }) {
  const charts = deviceExperience(ctx.report)?.charts ?? []
  const drawn = charts.filter(chart => chart.points.length >= 2 && chart.points.some(point => typeof point.ui_max_ms === 'number' && point.ui_max_ms > 0))
  if (!drawn.length) return <p className="rr-device-experience-empty">No device step settled on a screen, so there is no UI time to draw.</p>
  return <div>{drawn.map(chart => <DeviceExperienceChartFigure key={chart.session_key} chart={chart} timeZone={ctx.timeZone} />)}</div>
}
