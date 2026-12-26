import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import type { DeviceEvidenceList, DeviceExperienceDevice, MetricsHistoryPoint, RunArchiveReport, TestSummary } from '../../types'
import { getErrorMessage } from '../../utils/errorUtils'
import { deviceOmissionSummary } from '../deviceOmissionText'
import SectionTimeline from '../runReport/SectionTimeline'
import type { TimelineAnnotation } from '../runReport/SynchronizedTimeline'
import { DEVICE_AREA_TIMELINE_GRAPHS } from '../runReport/timelineGraphModel'
import type { TimelineOverlay } from '../runReport/timelineOverlays'
import type { ReportViewState } from '../runReport/reportViewState'
import { deviceExperienceApi } from './deviceExperienceApi'
import {
  defaultLaneMetricView,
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
  stepStartedAt,
} from './deviceLaneModel'
import DeviceLaneRow, { type LaneStepsState } from './DeviceLaneRow'
import DeviceLogViewer, { type DeviceLogFocus } from './DeviceLogViewer'
import { deviceLogOmissionText, laneDeviceLogOmissions, laneDeviceLogs, laneDeviceLogUnreadable, stepForLogTime, stepZoomWindow } from './deviceLogModel'
import DeviceStepPanel from './DeviceStepPanel'
import DeviceStepTables from './DeviceStepTables'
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
  const why = leftOut > 0 ? ` Why: ${deviceOmissionSummary(evidence?.omitted ?? {})}.` : ''
  if (evidence?.incomplete || leftOut > 0) notes.push(`Some device video, screenshots or logs were not kept in the archive${leftOut > 0 ? ` (${leftOut.toLocaleString()} left out)` : ''}.${why}`)
  return notes
}

/** The report's row of a lane's VUser, which covers all its sessions: the lane's own session is only the latest. */
function laneDevice(lane: DeviceLane, report: RunArchiveReport): DeviceExperienceDevice | undefined {
  return report.device_experience?.devices?.find(device => device.group === lane.group && device.vuser_id === lane.vuserId)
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

// focus changes when the reader selected the step (not when a log line did).
interface Selection { laneId: string; eventId: string; focus?: number }

/**
 * The run report's Device area (MP4.2): the figures of each step and device,
 * then the load curves and one lane per device on the same time axis, one cursor across them all. A step opens
 * its timings, screenshot and crash excerpt, and plays the session's screen
 * video from the step.
 */
export default function DeviceExperienceArea({ testId, test, report, history, annotations, loading, error, viewState, onViewStateChange, timeAxis, onTimeAxisChange }: Props) {
  const [evidence, setEvidence] = useState<DeviceEvidenceList | null>(null)
  const [evidenceError, setEvidenceError] = useState('')
  const [steps, setSteps] = useState<Record<string, LaneStepsState>>({})
  const [selection, setSelection] = useState<Selection | null>(null)
  const [expanded, setExpanded] = useState<Record<string, ReadonlySet<number>>>({})
  const [chosenView, setChosenView] = useState<LaneMetricView | null>(null)
  const [video, setVideo] = useState<(DeviceVideoRequest & { laneId: string }) | null>(null)
  const [logFocus, setLogFocus] = useState<(DeviceLogFocus & { laneId: string }) | null>(null)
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
  const metricView = useMemo(() => chosenView ?? defaultLaneMetricView(lanes, history), [chosenView, lanes, history])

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
  // Files already deleted keep no date, though a longer retention set since gives one.
  const expiresAt = report.device_experience?.evidence_deleted_at ? undefined : evidence?.expires_at
  const evidenceUnavailable = Boolean(evidenceError)
  const evidenceLoading = !evidence && !evidenceError
  const notes = omissionNotes(report, evidence)
  const playerLane = lanes.find(lane => lane.id === (video?.laneId ?? selected?.lane.id)) ?? lanes.find(lane => laneVideoSegments(lane).length > 0)

  // A step selected on a lane or the timeline shows the lane's device log
  // from its start (in its own session's log), its crash excerpt's lines
  // marked. The focus is made here, as the selection changes, and never
  // again when steps or lanes reload.
  // The log is shown from the step's own start (its preparation's lines
  // too), the start a line's time is matched against (stepAtTime), not
  // where the lane draws it.
  const focusLog = useCallback((laneId: string, step: PlacedStep) => {
    setLogFocus(current => ({ laneId, atMs: stepStartedAt(step.row) ?? step.start, recording: step.row.recording, crashLines: step.row.crash?.lines, nonce: (current?.nonce ?? 0) + 1 }))
  }, [])
  const focusRequests = useRef(0)
  const selectStep = useCallback((lane: DeviceLane, step: PlacedStep) => {
    setSelection({ laneId: lane.id, eventId: step.row.event_id, focus: ++focusRequests.current })
    focusLog(lane.id, step)
  }, [focusLog])
  // A log line's time selects the lane's step at that time, and a crash
  // jump the crashed step whose excerpt holds the crash line; the log stays
  // where it is. The step is shown on its lane (its iteration expanded); a
  // lane whose steps are not loaded yet loads them and selects it then.
  const [logSelection, setLogSelection] = useState<{ laneId: string; atMs?: number; crashText?: string } | null>(null)
  const viewFrom = viewState.from
  const viewTo = viewState.to
  const timelineLength = timelineData.length
  const revealStep = useCallback((laneId: string, step: PlacedStep) => {
    setSelection({ laneId, eventId: step.row.event_id })
    const iteration = step.row.iteration ?? 0
    setExpanded(current => current[laneId]?.has(iteration) ? current : { ...current, [laneId]: new Set([...(current[laneId] ?? []), iteration]) })
    // A zoomed timeline moves to hold a step outside the window it draws,
    // keeping the width it shows (the zoom clamped to the run). One that
    // shows the whole run (no zoom, or a zoom that misses the run) does not.
    if (!laneWindow || typeof origin !== 'number' || typeof viewFrom !== 'number' || typeof viewTo !== 'number') return
    if (laneWindow.startIndex === 0 && laneWindow.endIndex === timelineLength - 1) return
    const width = Math.min(viewTo, laneWindow.to - origin) - Math.max(viewFrom, laneWindow.from - origin)
    const window = stepZoomWindow(step, origin, laneWindow.from - origin, laneWindow.to - origin, width)
    if (window) onViewStateChange(window)
  }, [laneWindow, timelineLength, origin, viewFrom, viewTo, onViewStateChange])
  const selectLogTime = useCallback((lane: DeviceLane) => (atMs: number | undefined, crashText?: string) => {
    const laneSteps = steps[lane.id]
    if (laneSteps?.status !== 'ready') {
      setLogSelection({ laneId: lane.id, atMs, crashText })
      loadSteps(lane)
      return
    }
    const step = stepForLogTime(laneSteps.steps ?? [], atMs, crashText)
    if (step) revealStep(lane.id, step)
  }, [steps, loadSteps, revealStep])
  useEffect(() => {
    if (!logSelection) return
    const laneSteps = steps[logSelection.laneId]
    if (laneSteps?.status === 'ready') {
      const step = stepForLogTime(laneSteps.steps ?? [], logSelection.atMs, logSelection.crashText)
      if (step) revealStep(logSelection.laneId, step)
      setLogSelection(null)
    } else if (laneSteps?.status === 'error') {
      setLogSelection(null)
    }
  }, [logSelection, steps, revealStep])
  const logLanes = useMemo(() => lanes
    .filter(lane => lane.sessionKey)
    .map(lane => {
      const omissions = laneDeviceLogOmissions(lane.recordings)
      const omitted = Object.values(omissions).reduce((total, count) => total + count, 0)
      return { lane, logs: laneDeviceLogs(lane.recordings), omitted, omittedText: omitted > 0 ? deviceLogOmissionText(omissions, laneDeviceLogUnreadable(lane.recordings)) : undefined }
    })
    .filter(item => item.logs.length > 0 || item.omitted > 0), [lanes])
  const toggleIteration = useCallback((laneId: string, iteration: number) => setExpanded(current => {
    const next = new Set(current[laneId] ?? [])
    if (next.has(iteration)) next.delete(iteration)
    else next.add(iteration)
    return { ...current, [laneId]: next }
  }), [])
  const selectOverlay = useCallback((overlay: TimelineOverlay) => {
    const ref = overlay.ref?.startsWith('device-step:') ? overlay.ref.slice('device-step:'.length) : ''
    const separator = ref.indexOf('\u0000')
    if (separator <= 0) return
    const laneId = ref.slice(0, separator)
    const eventId = ref.slice(separator + 1)
    setSelection({ laneId, eventId, focus: ++focusRequests.current })
    const step = steps[laneId]?.steps?.find(item => item.row.event_id === eventId)
    if (step) focusLog(laneId, step)
  }, [steps, focusLog])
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
          <p>How long each step took on each device, then each device observer&apos;s steps under the load curves.</p>
        </div>
      </div>
      <DeviceStepTables experience={report.device_experience} />
      <p className="run-report-muted">Below, the steps and load curves share one time axis. Step times are on the load generator&apos;s clock, the clock the load metrics use. A crash excerpt&apos;s time is the device&apos;s own; a kept device log maps its lines onto the generator clock with the device clock offset measured as its session opened.</p>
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
            <select value={metricView} onChange={event => setChosenView(event.target.value as LaneMetricView)}>
              {(Object.keys(LANE_METRIC_VIEWS) as LaneMetricView[]).map(view => <option key={view} value={view}>{LANE_METRIC_VIEWS[view].label}</option>)}
            </select>
          </label>
          <span className="device-lanes-legend" aria-hidden="true">
            <i className="device-step-passed" /> Passed <i className="device-step-failed" /> Failed <i className="device-step-crashed" /> Crashed, closed or not responding <i className="device-event-mark device-event-not_responding" /> Not responding mark <i className="device-event-mark device-event-launch" /> Launch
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
            videoNotes={laneDevice(lane, report)?.evidence?.video_notes}
            pixelsNote={laneDevice(lane, report)?.pixels_note}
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
      {logLanes.length > 0 && (
        <div className="device-logs" role="region" aria-label="Device logs">
          {logLanes.map(({ lane, logs, omitted, omittedText }) => (
            <DeviceLogViewer
              key={lane.id}
              testId={testId}
              laneLabel={lane.label}
              sessionKey={lane.sessionKey!}
              logs={logs}
              omitted={omitted}
              omittedText={omittedText}
              canRead={canDownload}
              expired={expired}
              expiresAt={expiresAt}
              evidenceLoading={evidenceLoading}
              evidenceUnavailable={evidenceUnavailable}
              origin={origin}
              clock={clock}
              focus={logFocus?.laneId === lane.id ? logFocus : undefined}
              onSelectTime={selectLogTime(lane)}
            />
          ))}
        </div>
      )}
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
            expiresAt={expiresAt}
            evidenceUnavailable={evidenceUnavailable}
            evidenceLoading={evidenceLoading}
            seek={seek}
            onPlayFromHere={playFromHere(selected.lane.id)}
            onClose={closeStep}
            focusRequest={selection?.focus}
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
              expiresAt={expiresAt}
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
