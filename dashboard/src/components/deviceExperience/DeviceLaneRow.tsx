import { memo, useMemo } from 'react'
import { ComposedChart, Line, ReferenceLine, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'

import type { DeviceSessionSteps, MetricsHistoryPoint } from '../../types'
import { chartTooltipContentStyle, chartTooltipLabelStyle } from '../chartTooltipTheme'
import { appBuildText } from '../deviceAppText'
import { deviceHeatText, deviceModelText, deviceSystemName, deviceTemperatureUnknownText, deviceWindowText } from '../deviceConditions'
import { deviceSeriesKey } from '../deviceHistorySeries'
import { reportTime } from '../runReport/metricVocabulary'
import { nearestTimelineTick } from '../runReport/timelineSampling'
import {
  deviceEventMarks,
  deviceVUserName,
  expandedIterationsShown,
  LANE_METRIC_VIEWS,
  laneSamplesEmptyText,
  laneTrackItems,
  networkSegments,
  outcomeText,
  trackPosition,
  type DeviceLane,
  type LaneMetricView,
  type PlacedStep,
} from './deviceLaneModel'

export interface LaneStepsState {
  status: 'idle' | 'loading' | 'ready' | 'error'
  data?: DeviceSessionSteps
  steps?: PlacedStep[]
  error?: string
}

// The plot area of a timeline lane chart: its left margin plus its y axis,
// and its right margin (SynchronizedTimeline's LaneChart), so the step track
// lines up with the load graphs above.
const PLOT_LEFT_PX = 52
const PLOT_RIGHT_PX = 24
/** Markers drawn on the sparkline at most; past it the track's own marks remain. */
const MAX_CHART_MARKS = 200

function stepLabel(step: PlacedStep): string {
  const time = step.row.ready_before_tap ? 'not timed (its screen was already there)' : step.row.transition === 'not_timed' ? 'not timed' : `${Math.round(step.lengthMs).toLocaleString()} ms`
  return `${step.row.name || 'Step'}, ${time}, ${outcomeText(step)}`
}

interface Props {
  lane: DeviceLane
  state: LaneStepsState
  /** Why the device has no video, or not all of it, and what may still be on it (evidence.video_notes). */
  videoNotes?: readonly string[]
  /** Why screenshots and video were not kept after a secret reached the device (pixels_note). */
  pixelsNote?: string
  /** The history points in the window (the timeline's), with the device series. */
  points: MetricsHistoryPoint[]
  from: number
  to: number
  origin?: number
  /** Times read as clock times (the timeline's clock axis). */
  clock?: boolean
  /** How far before `from` the first drawn sample's interval starts (steps there sit at the left edge). */
  lead?: number
  metricView: LaneMetricView
  selectedEventId?: string
  expanded: ReadonlySet<number>
  // Callbacks take the lane, so the area passes the same functions to every
  // lane and a lane re-renders only when its own props change.
  onSelectStep: (lane: DeviceLane, step: PlacedStep) => void
  onToggleIteration: (laneId: string, iteration: number) => void
  onLoadSteps: (lane: DeviceLane) => void
  syncId?: string
}

/**
 * One device's lane: its steps as bars from their start, as long as their
 * screen took, coloured by outcome; its launch and crash markers; its
 * sparklines; and the network profile strip when steps ran under one. The
 * sparkline chart shares the load graphs' hover, so one cursor crosses the
 * timeline and every lane.
 */
function DeviceLaneRow({ lane, state, videoNotes, pixelsNote, points, from, to, origin, clock = false, lead = 0, metricView, selectedEventId, expanded, onSelectStep, onToggleIteration, onLoadSteps, syncId = 'metrics' }: Props) {
  const steps = useMemo(() => state.steps ?? [], [state.steps])
  const allItems = useMemo(() => laneTrackItems(steps, from, to, expanded, lead), [steps, from, to, expanded, lead])
  const items = allItems.filter(item => item.kind !== 'capped')
  const capped = allItems.flatMap(item => (item.kind === 'capped' ? [item] : []))
  const regroupable = useMemo(() => expandedIterationsShown(steps, from, to, expanded, lead), [steps, from, to, expanded, lead])
  const marks = useMemo(() => deviceEventMarks(steps).filter(mark => mark.at >= from - lead && mark.at <= to), [steps, from, to, lead])
  const network = useMemo(() => networkSegments(steps).filter(segment => segment.end >= from - lead && segment.start <= to), [steps, from, to, lead])
  const view = LANE_METRIC_VIEWS[metricView]
  const deviceLabel = lane.session?.device_label || lane.label
  const series = useMemo(() => view.series.map(item => ({ ...item, key: deviceSeriesKey(item.metric, deviceLabel) })), [view, deviceLabel])
  const chartRows = useMemo(() => points.filter(point => typeof point.timestampMs === 'number' && series.some(item => typeof point[item.key] === 'number')), [points, series])
  const facts = [lane.group, lane.vuserId !== undefined ? deviceVUserName(lane.vuserId, Boolean(lane.session)) : undefined, lane.session?.device_tag ? `Device ${lane.session.device_tag}` : undefined].filter(Boolean).join(' · ')
  const session = lane.session
  // An iOS session says what it ran on; the lane's label need not hold it.
  const conditions = session?.device_kind ? [
    deviceModelText(session.model ?? '', session.device_kind),
    session.platform_version && `${deviceSystemName(session.model)} ${session.platform_version}`,
    appBuildText(session.app_version, session.app_build) && `app ${appBuildText(session.app_version, session.app_build)}`,
    deviceWindowText(session),
  ].filter(Boolean).join(' · ') : ''
  // A device's normal readings are said too, so that they can be compared between runs.
  const normal = session?.device_kind && session.device_kind !== 'simulator' && session.thermal_start && session.thermal_end ? `thermal state: ${session.thermal_start} at the start, ${session.thermal_end} at the end` : ''
  const heat = session ? deviceHeatText(session) || deviceTemperatureUnknownText(session) || normal : ''
  // The recordings' count matters also when none was lost: Appium may be set to keep every file on the iPad.
  const recorded = session?.video_recordings && !videoNotes?.some(note => note.includes('taken on it')) ? session.video_recordings : 0
  // The script's opt-in kept screenshots and video after a secret reached the device.
  const keptSecret = lane.recordings.some(recording => Boolean(recording.record?.pixels_kept_despite))
  // The server names a failure only when no row reached the device and none
  // passed; the lane shows it only when every row it got failed.
  const failure = lane.emptyReason || (state.status === 'ready' && state.data?.steps.every(row => !row.success) ? state.data.failure_reason : undefined)
  const unreadable = state.data?.unreadable_rows ?? 0
  const plot = { marginLeft: PLOT_LEFT_PX, marginRight: PLOT_RIGHT_PX }
  return (
    <div className="run-report-timeline-lane device-lane" data-testid="device-lane" data-lane={lane.id}>
      <div className="run-report-lane-label">
        <strong>{lane.label}</strong>
        {facts && <span>{facts}</span>}
        {conditions && <span>{conditions}</span>}
        {heat && <span role="note">{heat}</span>}
        {pixelsNote && <span role="note">{pixelsNote}</span>}
        {videoNotes?.map(note => <span key={note} role="note">{note}</span>)}
        {recorded > 0 && <span role="note">{recorded === 1 ? '1 screen recording was' : `${recorded.toLocaleString()} screen recordings were`} taken on it</span>}
        {keptSecret && <span role="note">Screenshots and video were kept after a secret reached the device, because the script turns that on. They may show the secret.</span>}
        {state.data?.truncated && <span>First {state.data.steps.length.toLocaleString()} of {state.data.total.toLocaleString()} steps</span>}
        {unreadable > 0 && <span role="note">{unreadable.toLocaleString()} {unreadable === 1 ? 'row' : 'rows'} of this device could not be read and {unreadable === 1 ? 'is' : 'are'} left out</span>}
      </div>
      <div className="run-report-lane-chart device-lane-body">
        {failure ? (
          <p className="device-lane-empty" role="note">{failure}</p>
        ) : state.status === 'idle' ? (
          <p className="device-lane-empty"><button type="button" className="btn btn-sm btn-ghost" onClick={() => onLoadSteps(lane)}>Load steps</button></p>
        ) : state.status === 'loading' ? (
          <p className="device-lane-empty">Loading steps…</p>
        ) : state.status === 'error' ? (
          <p className="device-lane-empty" role="alert">
            {state.error || 'The steps could not be loaded.'}{' '}
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => onLoadSteps(lane)}>Retry</button>
          </p>
        ) : steps.length === 0 ? (
          <p className="device-lane-empty">No steps recorded for this session.</p>
        ) : (
          <>
            <div className="device-step-track" style={plot} role="group" aria-label={`Steps on ${lane.label}`}>
              {items.map(item => {
                if (item.kind === 'iteration') {
                  const { block } = item
                  const position = trackPosition(block.start, block.end, from, to)
                  const outcome = block.crashed ? 'crashed' : block.failed ? 'failed' : 'passed'
                  const problems = [block.failed ? `${block.failed} failed` : '', block.crashed ? `${block.crashed} crashed, closed or not responding` : ''].filter(Boolean).join(', ')
                  return (
                    <button
                      key={`iteration-${block.iteration}-${block.start}`}
                      type="button"
                      className={`device-iteration device-step-${outcome}`}
                      style={{ left: `${position.left}%`, width: `max(${position.width}%, 4px)` }}
                      aria-label={`Iteration ${block.iteration}: ${block.steps.length} steps${problems ? `, ${problems}` : ''}. Show its steps`}
                      title={`Iteration ${block.iteration}: ${block.steps.length} steps${problems ? `, ${problems}` : ''}`}
                      onClick={() => onToggleIteration(lane.id, block.iteration)}
                    />
                  )
                }
                const { step } = item
                const position = trackPosition(step.start, step.end, from, to)
                const selected = step.row.event_id === selectedEventId
                return (
                  <button
                    key={step.row.event_id}
                    type="button"
                    className={`device-step device-step-${step.outcome}${selected ? ' is-selected' : ''}`}
                    style={{ left: `${position.left}%`, width: `max(${position.width}%, 3px)` }}
                    aria-label={stepLabel(step)}
                    aria-pressed={selected}
                    title={`${stepLabel(step)} · ${reportTime(step.start, 'hover', { origin, clock })}`}
                    data-testid="device-step"
                    onClick={() => onSelectStep(lane, step)}
                  />
                )
              })}
              {marks.map(mark => (
                <span
                  key={mark.id}
                  className={`device-event-mark device-event-${mark.kind}`}
                  style={{ left: `${trackPosition(mark.at, mark.at, from, to).left}%` }}
                  title={mark.label}
                  aria-hidden="true"
                />
              ))}
            </div>
            {regroupable.length > 0 && (
              <p className="device-lane-note">
                {regroupable.map(iteration => (
                  <button key={iteration} type="button" className="btn btn-sm btn-ghost" onClick={() => onToggleIteration(lane.id, iteration)}>Group iteration {iteration}</button>
                ))}
              </p>
            )}
            {capped.map((item, index) => (
              <p key={`capped-${item.iteration}-${index}`} className="device-lane-note run-report-muted" role="note">
                Iteration {item.iteration} shows its first {item.shown.toLocaleString()} of {item.total.toLocaleString()} steps in this window; zoom in to see the rest.
              </p>
            ))}
            {marks.length > 0 && (
              <ul className="device-event-list" aria-label={`Events on ${lane.label}`}>
                {marks.slice(0, 12).map(mark => (
                  <li key={mark.id}>
                    <button type="button" className={`btn btn-sm btn-ghost device-event-${mark.kind}`} onClick={() => onSelectStep(lane, mark.step)}>
                      {mark.label} · {reportTime(mark.at, 'axis', { origin, clock })}
                    </button>
                  </li>
                ))}
                {marks.length > 12 && <li className="run-report-muted">{marks.length - 12} more in this window</li>}
              </ul>
            )}
            {network.length > 0 && (
              <div className="device-network-strip" style={plot} role="group" aria-label="Network profile">
                {network.map(segment => {
                  const position = trackPosition(segment.start, segment.end, from, to)
                  return (
                    <span key={`${segment.profile}-${segment.start}`} className={`device-network-segment${segment.profile === 'none' ? ' is-none' : ''}`} style={{ left: `${position.left}%`, width: `max(${position.width}%, 2px)` }} title={`Network profile: ${segment.profile}`}>
                      {position.width > 8 ? segment.profile : ''}
                    </span>
                  )
                })}
              </div>
            )}
          </>
        )}
        {chartRows.length > 0 ? (
          <div className="device-lane-sparkline" aria-label={`${view.label} on ${lane.label}`}>
            <ResponsiveContainer width="100%" height={64}>
              <ComposedChart data={chartRows} syncId={syncId} syncMethod={nearestTimelineTick} margin={{ top: 4, right: PLOT_RIGHT_PX, bottom: 2, left: 4 }}>
                <XAxis dataKey="timestampMs" type="number" domain={[from, to]} allowDataOverflow hide />
                <YAxis yAxisId="primary" stroke="var(--text-muted)" fontSize={10} width={48} domain={[0, 'auto']} tickCount={3} />
                <YAxis yAxisId="secondary" hide domain={[0, 'auto']} />
                <Tooltip
                  labelFormatter={value => reportTime(Number(value), 'hover', { origin, clock })}
                  formatter={(value, name) => {
                    const item = series.find(entry => entry.name === name)
                    return [typeof value === 'number' ? `${value.toFixed(1)} ${item?.unit ?? ''}` : '—', String(name)]
                  }}
                  contentStyle={chartTooltipContentStyle}
                  labelStyle={chartTooltipLabelStyle}
                />
                {marks.length <= MAX_CHART_MARKS && marks.map(mark => (
                  <ReferenceLine key={mark.id} yAxisId="primary" x={mark.at} stroke={mark.kind === 'launch' ? 'var(--accent)' : mark.kind === 'crash' ? 'var(--danger)' : 'var(--warning)'} strokeDasharray={mark.kind === 'launch' ? '3 3' : undefined} ifOverflow="hidden" />
                ))}
                {series.map((item, index) => (
                  <Line key={item.key} yAxisId={index === 0 ? 'primary' : 'secondary'} type="monotone" dataKey={item.key} name={item.name} stroke={item.color} dot={chartRows.length === 1 ? { r: 2 } : false} isAnimationActive={false} connectNulls strokeWidth={1.5} />
                ))}
              </ComposedChart>
            </ResponsiveContainer>
          </div>
        ) : !failure && (
          <p className="device-lane-note run-report-muted">{laneSamplesEmptyText(metricView, points, deviceLabel, lane.session)}</p>
        )}
      </div>
    </div>
  )
}

export default memo(DeviceLaneRow)
