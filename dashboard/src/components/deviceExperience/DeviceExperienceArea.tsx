import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import type { DeviceEvidenceList, MetricsHistoryPoint, RunArchiveReport, TestSummary } from '../../types'
import { getErrorMessage } from '../../utils/errorUtils'
import SectionTimeline from '../runReport/SectionTimeline'
import type { TimelineAnnotation } from '../runReport/SynchronizedTimeline'
import { DEVICE_AREA_TIMELINE_GRAPHS } from '../runReport/timelineGraphModel'
import type { TimelineOverlay } from '../runReport/timelineOverlays'
import type { ReportViewState } from '../runReport/reportViewState'
import { deviceExperienceApi } from './deviceExperienceApi'
import {
  deviceEventMarks,
  deviceEventOverlays,
  deviceLanes,
  deviceLaneWindow,
  laneVideoSegments,
  placeSteps,
  videoSeekForStep,
  withDeviceUiTime,
  LANE_METRIC_VIEWS,
  type DeviceLane,
  type LaneMetricView,
  type PlacedStep,
} from './deviceLaneModel'
import DeviceLaneRow, { type LaneStepsState } from './DeviceLaneRow'
import DeviceStepPanel from './DeviceStepPanel'
import DeviceVideoPlayer, { type DeviceVideoRequest } from './DeviceVideoPlayer'
import './DeviceExperience.css'

/** Lanes whose steps load as the area opens; the rest load on request. */
const AUTO_LOADED_LANES = 6
/** Steps reads in flight at once: the server admits two drill-downs per caller. */
export const MAX_STEPS_LOADS = 2
const NO_ITERATIONS: ReadonlySet<number> = new Set()
const IDLE: LaneStepsState = { status: 'idle' }
const EMPTY: LaneStepsState = { status: 'ready' }

/**
 * One mount's steps reads: the lanes asked for, those whose read failed
 * (read again only when asked), those waiting, and how many are in flight.
 */
interface StepsReads {
  controller: AbortController
  requested: Set<string>
  failed: Set<string>
  queue: DeviceLane[]
  inFlight: number
}

/** The longest a busy steps read waits before its one retry. */
const MAX_STEPS_RETRY_WAIT_MS = 5000

/**
 * How long to wait before reading a session's steps again after a busy
 * answer (429: the caller's archive drill-downs are all in flight): the
 * server's Retry-After, at most MAX_STEPS_RETRY_WAIT_MS; undefined for any
 * other failure.
 */
function busyRetryWaitMs(caught: unknown): number | undefined {
  const failure = caught as { status?: unknown; retryAfterSeconds?: unknown } | null
  if (failure?.status !== 429) return undefined
  const seconds = typeof failure.retryAfterSeconds === 'number' && Number.isFinite(failure.retryAfterSeconds) ? failure.retryAfterSeconds : 2
  return Math.min(MAX_STEPS_RETRY_WAIT_MS, Math.max(0, seconds * 1000))
}

function waitUnlessAborted(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise(resolve => {
    const timer = setTimeout(resolve, ms)
    signal.addEventListener('abort', () => { clearTimeout(timer); resolve() }, { once: true })
  })
}

function newStepsReads(): StepsReads {
  return { controller: new AbortController(), requested: new Set(), failed: new Set(), queue: [], inFlight: 0 }
}

/** What the area leaves out: sessions past the report's lists, and evidence the archive did not keep. */
function omissionNotes(report: RunArchiveReport, evidence: DeviceEvidenceList | null): string[] {
  const notes: string[] = []
  // device_sessions_omitted counts the stale records too, whose VUsers are
  // listed (with an older record): they get a note of their own.
  const stale = Math.max(0, report.device_sessions_stale ?? 0)
  const sessions = Math.max(0, (report.device_sessions_omitted ?? 0) - stale)
  const unopened = report.device_sessions_unopened_omitted ?? 0
  if (sessions > 0) notes.push(`${sessions.toLocaleString()} more device ${sessions === 1 ? 'session is' : 'sessions are'} not listed in this report, so ${sessions === 1 ? 'it has' : 'they have'} no lane.`)
  if (stale > 0) notes.push(`${stale.toLocaleString()} device session ${stale === 1 ? 'record' : 'records'} sent when a VUser ended ${stale === 1 ? 'was' : 'were'} not kept, so a lane may show an older device record.`)
  if (unopened > 0) notes.push(`${unopened.toLocaleString()} more ${unopened === 1 ? 'VUser' : 'VUsers'} with no device session record ${unopened === 1 ? 'is' : 'are'} not listed.`)
  const leftOut = Object.values(evidence?.omitted ?? {}).reduce((sum, count) => sum + (Number.isFinite(count) ? count : 0), 0)
  if (evidence?.incomplete || leftOut > 0) notes.push(`Some device video or screenshots were not kept in the archive${leftOut > 0 ? ` (${leftOut.toLocaleString()} left out)` : ''}.`)
  return notes
}

interface Props {
  testId: string
  test: TestSummary
  report: RunArchiveReport
  /** The report's timeline history (the Performance timeline's). */
  history: MetricsHistoryPoint[]
  annotations?: TimelineAnnotation[]
  loading?: boolean
  error?: string
  viewState: ReportViewState
  onViewStateChange: (change: ReportViewState) => void
  timeAxis?: 'elapsed' | 'clock'
  onTimeAxisChange?: (axis: 'elapsed' | 'clock') => void
}

interface Selection { laneId: string; eventId: string }

/**
 * The run report's Device area (MP4.2): the load curves, then one lane per
 * device on the same time axis, one cursor across them all. A step opens
 * its timings, screenshot and crash excerpt, and plays the session's screen
 * video from the step.
 */
export default function DeviceExperienceArea({ testId, test, report, history, annotations, loading, error, viewState, onViewStateChange, timeAxis, onTimeAxisChange }: Props) {
  const [evidence, setEvidence] = useState<DeviceEvidenceList | null>(null)
  const [evidenceError, setEvidenceError] = useState('')
  const [steps, setSteps] = useState<Record<string, LaneStepsState>>({})
  const [selection, setSelection] = useState<Selection | null>(null)
  const [expanded, setExpanded] = useState<Record<string, ReadonlySet<number>>>({})
  const [metricView, setMetricView] = useState<LaneMetricView>('cpu_memory')
  const [video, setVideo] = useState<(DeviceVideoRequest & { laneId: string }) | null>(null)
  const reads = useRef<StepsReads>(newStepsReads())
  const playerRef = useRef<HTMLDivElement | null>(null)
  const clock = timeAxis === 'clock'

  // The steps reads of one mount: aborted, and started afresh, when the
  // area unmounts or its run changes.
  useEffect(() => {
    const current = newStepsReads()
    reads.current = current
    return () => current.controller.abort()
  }, [testId])

  useEffect(() => {
    const controller = new AbortController()
    deviceExperienceApi.sessions(testId, controller.signal)
      .then(list => setEvidence(list))
      .catch(caught => { if (!controller.signal.aborted) setEvidenceError(getErrorMessage(caught, 'The device sessions could not be listed.')) })
    return () => controller.abort()
  }, [testId])

  const lanes = useMemo(() => deviceLanes(test, report, evidence?.sessions ?? []), [test, report, evidence])

  // Each lane reads one session's steps; at most MAX_STEPS_LOADS reads run at
  // once and the rest wait their turn. A busy answer is asked again once,
  // after the server's Retry-After; a failed read can be asked for again.
  const pump = useCallback(() => {
    const current = reads.current
    const { signal } = current.controller
    while (!signal.aborted && current.inFlight < MAX_STEPS_LOADS && current.queue.length > 0) {
      const lane = current.queue.shift()!
      current.inFlight += 1
      deviceExperienceApi.steps(testId, lane.sessionKey!, signal)
        .catch(async caught => {
          const wait = busyRetryWaitMs(caught)
          if (wait === undefined || signal.aborted) throw caught
          await waitUnlessAborted(wait, signal)
          return deviceExperienceApi.steps(testId, lane.sessionKey!, signal)
        })
        .then(data => {
          if (!signal.aborted) setSteps(state => ({ ...state, [lane.id]: { status: 'ready', data, steps: placeSteps(data.steps) } }))
        })
        .catch(caught => {
          if (signal.aborted) return
          current.requested.delete(lane.id)
          current.failed.add(lane.id)
          setSteps(state => ({ ...state, [lane.id]: { status: 'error', error: getErrorMessage(caught, 'The steps could not be loaded.') } }))
        })
        .finally(() => {
          current.inFlight -= 1
          if (!signal.aborted) pump()
        })
    }
  }, [testId])

  const loadSteps = useCallback((lane: DeviceLane) => {
    const current = reads.current
    if (!lane.sessionKey || current.requested.has(lane.id)) return
    current.failed.delete(lane.id)
    current.requested.add(lane.id)
    setSteps(state => ({ ...state, [lane.id]: { status: 'loading' } }))
    current.queue.push(lane)
    pump()
  }, [pump])

  useEffect(() => {
    const failed = reads.current.failed
    lanes.filter(lane => lane.sessionKey && !lane.emptyReason).slice(0, AUTO_LOADED_LANES).filter(lane => !failed.has(lane.id)).forEach(loadSteps)
  }, [lanes, loadSteps])

  const placed = useMemo(() => lanes.map(lane => ({ lane, steps: steps[lane.id]?.steps ?? [] })), [lanes, steps])
  // Keyed by the lane's label, which is unique (two sessions on one device model are told apart).
  const timelineData = useMemo(() => withDeviceUiTime(history, placed.map(({ lane, steps: laneSteps }) => ({ label: lane.label, steps: laneSteps }))), [history, placed])
  const overlays = useMemo<TimelineOverlay[]>(() => deviceEventOverlays(placed.map(({ lane, steps: laneSteps }) => ({ lane, marks: deviceEventMarks(laneSteps) }))), [placed])
  const startedAtMs = Date.parse(test.started_at || '')
  const origin = Number.isFinite(startedAtMs) ? startedAtMs : timelineData.find(point => Number.isFinite(point.timestampMs))?.timestampMs
  const laneWindow = useMemo(() => deviceLaneWindow(timelineData, viewState.from, viewState.to, Number.isFinite(startedAtMs) ? startedAtMs : undefined), [timelineData, viewState.from, viewState.to, startedAtMs])
  const windowPoints = useMemo(() => (laneWindow ? timelineData.slice(laneWindow.startIndex, laneWindow.endIndex + 1) : []), [timelineData, laneWindow])

  const selected = useMemo(() => {
    if (!selection) return null
    const lane = lanes.find(item => item.id === selection.laneId)
    const step = steps[selection.laneId]?.steps?.find(item => item.row.event_id === selection.eventId)
    return lane && step ? { lane, step } : null
  }, [lanes, selection, steps])
  const seek = selected ? videoSeekForStep(selected.step.row, selected.lane.recordings) : undefined
  const canDownload = Boolean(evidence?.can_download)
  const expired = Boolean(evidence?.expired)
  const evidenceUnavailable = Boolean(evidenceError)
  const evidenceLoading = !evidence && !evidenceError
  const notes = omissionNotes(report, evidence)
  const playerLane = lanes.find(lane => lane.id === (video?.laneId ?? selected?.lane.id)) ?? lanes.find(lane => laneVideoSegments(lane).length > 0)

  const selectStep = useCallback((lane: DeviceLane, step: PlacedStep) => setSelection({ laneId: lane.id, eventId: step.row.event_id }), [])
  const toggleIteration = useCallback((laneId: string, iteration: number) => setExpanded(current => {
    const next = new Set(current[laneId] ?? [])
    if (next.has(iteration)) next.delete(iteration)
    else next.add(iteration)
    return { ...current, [laneId]: next }
  }), [])
  const selectOverlay = useCallback((overlay: TimelineOverlay) => {
    const ref = overlay.ref?.startsWith('device-step:') ? overlay.ref.slice('device-step:'.length) : ''
    const separator = ref.indexOf('\u0000')
    if (separator > 0) setSelection({ laneId: ref.slice(0, separator), eventId: ref.slice(separator + 1) })
  }, [])
  const closeStep = useCallback(() => setSelection(null), [])
  const playFromHere = (laneId: string) => (target: { artifact: string; offsetSeconds: number }) => {
    setVideo(current => ({ laneId, artifact: target.artifact, offsetSeconds: target.offsetSeconds, nonce: (current?.nonce ?? 0) + 1 }))
    playerRef.current?.scrollIntoView?.({ block: 'nearest' })
  }

  return (
    <section className="device-experience" aria-label="Device experience" data-testid="device-experience">
      <div className="run-report-section-heading">
        <div>
          <h2>Device experience</h2>
          <p>Each device observer&apos;s steps under the load curves, on one time axis. Step times are on the load generator&apos;s clock, the clock the load metrics use; no device clock offset is recorded, so times read from the device log (crash excerpts) are the device&apos;s own.</p>
        </div>
      </div>
      <SectionTimeline
        section="device"
        lanes={DEVICE_AREA_TIMELINE_GRAPHS}
        startedAt={test.started_at}
        runId={testId}
        data={timelineData}
        annotations={annotations}
        overlays={overlays}
        onOverlaySelect={selectOverlay}
        loading={loading}
        error={error}
        viewState={viewState}
        onViewStateChange={onViewStateChange}
        hideWindowControls
        timeAxis={timeAxis}
        onTimeAxisChange={onTimeAxisChange}
      />
      <div className="device-lanes" role="region" aria-label="Device lanes">
        <div className="device-lanes-toolbar">
          <label>
            Lane metrics
            <select value={metricView} onChange={event => setMetricView(event.target.value as LaneMetricView)}>
              {(Object.keys(LANE_METRIC_VIEWS) as LaneMetricView[]).map(view => <option key={view} value={view}>{LANE_METRIC_VIEWS[view].label}</option>)}
            </select>
          </label>
          <span className="device-lanes-legend" aria-hidden="true">
            <i className="device-step-passed" /> Passed <i className="device-step-failed" /> Failed <i className="device-step-crashed" /> Crashed <i className="device-event-mark device-event-launch" /> Launch
          </span>
          {evidenceError && <span className="run-report-muted" role="note">{evidenceError}</span>}
        </div>
        {notes.map(note => <p key={note} className="run-report-muted device-lanes-note" role="note">{note}</p>)}
        {lanes.length === 0 && <p className="run-report-muted">No device sessions in this run.</p>}
        {laneWindow ? lanes.map(lane => (
          <DeviceLaneRow
            key={lane.id}
            lane={lane}
            state={steps[lane.id] ?? (lane.sessionKey ? IDLE : EMPTY)}
            points={windowPoints}
            from={laneWindow.from}
            to={laneWindow.to}
            lead={laneWindow.lead}
            origin={origin}
            clock={clock}
            metricView={metricView}
            selectedEventId={selection?.laneId === lane.id ? selection.eventId : undefined}
            expanded={expanded[lane.id] ?? NO_ITERATIONS}
            onSelectStep={selectStep}
            onToggleIteration={toggleIteration}
            onLoadSteps={loadSteps}
          />
        )) : lanes.length > 0 && <p className="run-report-muted">{loading ? 'Loading the run timeline…' : 'The run has no timed history to place device steps on.'}</p>}
      </div>
      <div className="device-experience-detail">
        {selected && (
          <DeviceStepPanel
            key={`${selected.lane.id}:${selected.step.row.event_id}`}
            testId={testId}
            laneLabel={selected.lane.label}
            step={selected.step}
            origin={origin}
            clock={clock}
            canDownload={canDownload}
            expired={expired}
            evidenceUnavailable={evidenceUnavailable}
            evidenceLoading={evidenceLoading}
            seek={seek}
            onPlayFromHere={playFromHere(selected.lane.id)}
            onClose={closeStep}
          />
        )}
        {playerLane && (
          <div className="device-player-card run-report-panel" ref={playerRef}>
            <h3>Screen video · {playerLane.label}</h3>
            <DeviceVideoPlayer
              key={playerLane.id}
              testId={testId}
              laneLabel={playerLane.label}
              segments={laneVideoSegments(playerLane)}
              canDownload={canDownload}
              expired={expired}
              evidenceUnavailable={evidenceUnavailable}
              evidenceLoading={evidenceLoading}
              request={video?.laneId === playerLane.id ? video : undefined}
            />
          </div>
        )}
      </div>
    </section>
  )
}
