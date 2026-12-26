import { deviceTitle } from '../deviceConditions'
import type {
  DeviceEvidenceArtifactEntry,
  DeviceEvidenceSession,
  DeviceSelectorEvidence,
  DeviceSession,
  DeviceSessionUnopened,
  DeviceStepRow,
  MetricsHistoryPoint,
  RunArchiveReport,
  TestSummary,
} from '../../types'
import { formatDateTime } from '../../utils/dateTime'
import { deviceSeriesKey, type DeviceHistoryMetric } from '../deviceHistorySeries'
import { SHARED_LIFECYCLE_VUSER } from './deviceAnswerModel'
import { timelineTimeBounds, timelineTimeWindow } from '../runReport/timelineSampling'
import type { TimelineOverlay } from '../runReport/timelineOverlays'

// The run report's Device area (MP4.2): one lane per device observer
// session, under the load curves on one time axis. Step start times are on
// the generator clock, the clock the load metrics use, so steps are placed
// with no clock mapping.

/**
 * The Device area appears for a report with at least one device session,
 * and for a run with an Appium group, so a group whose device never started
 * a session still shows its empty lane.
 */
export function runHasDeviceArea(test: Pick<TestSummary, 'groups'> | null | undefined, report: Pick<RunArchiveReport, 'device_sessions' | 'device_sessions_unopened'> | null | undefined): boolean {
  return Boolean(report?.device_sessions?.length) || Boolean(report?.device_sessions_unopened?.length) || Boolean(test?.groups?.some(group => group.protocol === 'appium'))
}

/**
 * One device lane: a device observer VUser's session, an Appium VUser with
 * no session record (usually its session did not open), or (reports written before the server listed those)
 * an Appium group with no session. A VUser whose parallel branches drive
 * devices of their own has one lane, which holds every branch's steps.
 */
export interface DeviceLane {
  /** Stable React key: the session key, or the group for an empty lane. */
  id: string
  /** The device label (model, platform, OS version, device tag), or the group; unique among the lanes. */
  label: string
  group: string
  vuserId?: number
  sessionKey?: string
  session?: DeviceSession
  /** The VUser wrote rows but has no device session record and no row that reached the device. */
  unopened?: DeviceSessionUnopened
  /** The evidence sessions (recordings) of this VUser, video and screenshots. */
  recordings: DeviceEvidenceSession[]
  /** Why the lane has no steps to load: no session record in the group, or every row of the VUser failed before reaching the device. */
  emptyReason?: string
}

// The group fallback stays neutral: the group may not have started (a late
// start offset after an early stop) or its session may not have opened.
const NO_SESSION_REASON = 'No device session record in this group. Its VUsers may not have started, or their sessions did not open. If a session failed to open, the generator log gives a short reason.'
// Sessions past the report's list have no lane: the group may be one of them.
const NO_LISTED_SESSION_REASON = 'No device session of this group is listed in this report, which leaves some sessions out (see the note above).'

/**
 * What a report calls a device session's VUser, in the words of the report's
 * Device experience section (deviceVUserName in archive_device_sessions.go).
 * Only the shared init can be listed as not opened.
 */
export function deviceVUserName(vuserId: number, opened: boolean): string {
  if (vuserId !== SHARED_LIFECYCLE_VUSER) return `VUser ${vuserId}`
  return opened ? 'shared init/teardown' : 'shared init'
}

/**
 * Why an unopened VUser's lane is empty: only when it has no step or every
 * step failed (its rows then hold nothing to draw). The wording stays
 * neutral, as a dropped session record looks the same as a session that
 * did not open.
 */
function unopenedReason(unopened: DeviceSessionUnopened): string | undefined {
  const whose = unopened.vuser_id === SHARED_LIFECYCLE_VUSER ? 'the group’s shared init' : 'this VUser'
  if (unopened.steps > 0 && unopened.failed_steps < unopened.steps) return undefined
  const failed = unopened.steps > 0 ? ` ${unopenedFailures(unopened)}` : ''
  const first = unopened.failure_reason ? ` First error: ${unopened.failure_reason}` : ''
  return `No device session record for ${whose}.${failed}${first}`
}

function unopenedFailures(unopened: DeviceSessionUnopened): string {
  return unopened.steps === 1 && unopened.failed_steps === 1
    ? 'Its one step failed.'
    : `${unopened.failed_steps.toLocaleString()} of ${unopened.steps.toLocaleString()} steps failed.`
}



/**
 * The steps route's session key (the server's DeviceSessionKey): the VUser
 * id, a dot and the group in unpadded base64url. A report written before the
 * key was listed gets it here.
 */
export function deviceSessionKey(group: string, vuserId: number): string {
  const bytes = new TextEncoder().encode(group)
  let binary = ''
  for (const byte of bytes) binary += String.fromCharCode(byte)
  return `${vuserId}.${btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')}`
}

function sessionLabel(session: DeviceSession): string {
  return session.device_label?.trim() || [session.manufacturer, session.model].filter(Boolean).join(' ') || 'Device'
}

/**
 * A device of a group's list whose session never opened, by its place in the
 * list, as the report's Device experience section names it: "Phones, device 2
 * (Galaxy S24, Android 14)", or "OS 14" when the platform is not known.
 */
export function listedDeviceName(group: string, selector: DeviceSelectorEvidence): string {
  const version = selector.platform_version?.trim()
  const about = [selector.name?.trim(), version && `${selector.platform?.trim() || 'OS'} ${version}`].filter(Boolean).join(', ')
  return `${group}, device ${selector.index}${about ? ` (${about})` : ''}`
}

function unopenedLabel(item: DeviceSessionUnopened): string {
  if (item.device_selector) return listedDeviceName(item.group, item.device_selector)
  const name = deviceVUserName(item.vuser_id, false)
  return item.vuser_id === SHARED_LIFECYCLE_VUSER ? `${item.group}, ${name}` : `${item.group} · ${name}`
}

/** Makes lane labels unique: the VUser, then the group, tell lanes with one label apart. */
function uniqueLabels(lanes: DeviceLane[]): void {
  const counts = (label: (lane: DeviceLane) => string) => {
    const seen = new Map<string, number>()
    for (const lane of lanes) seen.set(label(lane), (seen.get(label(lane)) ?? 0) + 1)
    return seen
  }
  const byLabel = counts(lane => lane.label)
  for (const lane of lanes) {
    if ((byLabel.get(lane.label) ?? 0) > 1 && lane.session && lane.vuserId !== undefined) lane.label = `${lane.label} · ${deviceVUserName(lane.vuserId, true)}`
  }
  const byVUser = counts(lane => lane.label)
  for (const lane of lanes) {
    if ((byVUser.get(lane.label) ?? 0) > 1) lane.label = `${lane.label} · ${lane.group || 'No group'}`
  }
}

/**
 * The lanes, in device-label order (then group and VUser): each listed
 * session with its recordings; then each Appium VUser with no session
 * record, with its first error; then, for a report written before those
 * were listed, each Appium group with neither.
 */
export function deviceLanes(test: Pick<TestSummary, 'groups'> | null | undefined, report: Pick<RunArchiveReport, 'device_sessions' | 'device_sessions_unopened' | 'device_sessions_omitted' | 'device_sessions_stale'> | null | undefined, evidence: readonly DeviceEvidenceSession[] = []): DeviceLane[] {
  const sessions = [...(report?.device_sessions ?? [])].sort((a, b) =>
    sessionLabel(a).localeCompare(sessionLabel(b)) || a.group.localeCompare(b.group) || a.vuser_id - b.vuser_id)
  const lanes: DeviceLane[] = sessions.map(session => {
    const key = session.session_key || deviceSessionKey(session.group, session.vuser_id)
    return {
      id: key,
      label: deviceTitle(sessionLabel(session), session.model),
      group: session.group,
      vuserId: session.vuser_id,
      sessionKey: key,
      session,
      recordings: evidence.filter(item => (item.group ?? '') === session.group && (item.vuser_id ?? 0) === session.vuser_id),
    }
  })
  const unopened = [...(report?.device_sessions_unopened ?? [])].sort((a, b) => a.group.localeCompare(b.group) || a.vuser_id - b.vuser_id)
  for (const item of unopened) {
    const key = item.session_key || deviceSessionKey(item.group, item.vuser_id)
    lanes.push({ id: key, label: unopenedLabel(item), group: item.group, vuserId: item.vuser_id, sessionKey: key, unopened: item, recordings: [], emptyReason: unopenedReason(item) })
  }
  const withLanes = new Set([...sessions.map(session => session.group), ...unopened.map(item => item.group)])
  const sessionsLeftOut = (report?.device_sessions_omitted ?? 0) - Math.max(0, report?.device_sessions_stale ?? 0) > 0
  for (const group of test?.groups ?? []) {
    if (group.protocol !== 'appium' || withLanes.has(group.name)) continue
    withLanes.add(group.name)
    lanes.push({ id: `group\u0000${group.name}`, label: group.name, group: group.name, recordings: [], emptyReason: sessionsLeftOut ? NO_LISTED_SESSION_REASON : NO_SESSION_REASON })
  }
  uniqueLabels(lanes)
  return lanes
}

export type StepOutcome = 'passed' | 'failed' | 'crashed'

/** A step on the track: from its start, as long as its screen took. */
export interface PlacedStep {
  row: DeviceStepRow
  start: number
  end: number
  /** ui_ms when the step settled, else its recorded time. */
  lengthMs: number
  outcome: StepOutcome
}

export function stepOutcome(row: DeviceStepRow): StepOutcome {
  if (row.has_crash) return 'crashed'
  return row.success ? 'passed' : 'failed'
}

/**
 * The kind of the step's crash or not-responding event, or undefined when it
 * has none. Without the excerpt the step's error says which it was: the full
 * error, or the short reason that an imported run has in its place.
 */
export function stepCrashKind(row: DeviceStepRow): string | undefined {
  if (row.crash?.kind) return row.crash.kind
  if (row.has_crash) return row.error?.startsWith('app_not_responding:') || row.error?.startsWith('the app stopped responding') ? 'app_not_responding' : 'app_crash'
  return row.background_crash
}

/** The outcome in words. A frozen app, and one closed from outside, are drawn as a crashed one, but did not crash. */
export function outcomeText(step: Pick<PlacedStep, 'row' | 'outcome'>): string {
  const { row, outcome } = step
  if (outcome !== 'crashed') return outcome
  if (stepCrashKind(row) === 'app_not_responding') return 'not responding'
  return row.crash?.closed_from_outside ? 'app closed' : outcome
}

/** A step's start time in ms, or undefined when it has none (absent, unparseable or the zero time). */
export function stepStartedAt(row: Pick<DeviceStepRow, 'started_at'>): number | undefined {
  const start = Date.parse(row.started_at ?? '')
  return Number.isFinite(start) && start > 0 ? start : undefined
}

/**
 * The steps placed with ui_ms as their length, earliest first. UI time, and
 * a launch's time, count from the step's command being sent, and so does the
 * time of a step whose screen was already there or came at a time not known,
 * so those bars start sent_offset_ms after the step (after its element lookup or launch
 * preparation); other bars, and rows from archives without the offset,
 * start at the step's start.
 */
export function placeSteps(rows: readonly DeviceStepRow[]): PlacedStep[] {
  return rows.flatMap(row => {
    const startedAt = stepStartedAt(row)
    if (startedAt === undefined) return []
    const ui = typeof row.ui_ms === 'number' && Number.isFinite(row.ui_ms)
    const length = ui ? row.ui_ms! : row.duration_ms
    const lengthMs = Number.isFinite(length) && length > 0 ? length : 0
    const offset = typeof row.sent_offset_ms === 'number' && Number.isFinite(row.sent_offset_ms) && row.sent_offset_ms > 0 && (ui || row.launch || row.ready_before_tap || (row.transition === 'not_timed' && Boolean(row.settle) && row.settle !== 'none')) ? row.sent_offset_ms : 0
    const start = startedAt + offset
    return [{ row, start, end: start + lengthMs, lengthMs, outcome: stepOutcome(row) }]
  }).sort((a, b) => a.start - b.start)
}

/** One iteration's steps, drawn as one block until it is expanded. */
export interface IterationBlock {
  iteration: number
  start: number
  end: number
  steps: PlacedStep[]
  failed: number
  crashed: number
}

/** Above this many steps in the window, the track groups steps by iteration. */
export const STEP_GROUP_THRESHOLD = 300

export function groupStepsByIteration(steps: readonly PlacedStep[]): IterationBlock[] {
  const blocks: IterationBlock[] = []
  for (const step of steps) {
    const iteration = step.row.iteration ?? 0
    let block = blocks[blocks.length - 1]
    // A VUser runs its iterations in order: a new number starts a new block.
    if (!block || block.iteration !== iteration) {
      block = { iteration, start: step.start, end: step.end, steps: [], failed: 0, crashed: 0 }
      blocks.push(block)
    }
    block.steps.push(step)
    block.start = Math.min(block.start, step.start)
    block.end = Math.max(block.end, step.end)
    if (step.outcome === 'failed') block.failed += 1
    if (step.outcome === 'crashed') block.crashed += 1
  }
  return blocks
}

/** The most steps an expanded iteration draws in the window; zooming in shows the rest. */
export const MAX_EXPANDED_ITERATION_STEPS = 500

/**
 * A track item: a step, an iteration's block, or a note that an expanded
 * iteration draws only its first steps in the window (not drawn on the track).
 */
export type TrackItem =
  | { kind: 'step'; step: PlacedStep }
  | { kind: 'iteration'; block: IterationBlock }
  | { kind: 'capped'; iteration: number; shown: number; total: number }

/**
 * What the track draws inside the window [from, to]: every step when there
 * are few, else one block per iteration with the expanded iterations' steps
 * (at most MAX_EXPANDED_ITERATION_STEPS each) in place of their blocks.
 */
export function laneTrackItems(steps: readonly PlacedStep[], from: number, to: number, expanded: ReadonlySet<number> = new Set(), lead = 0): TrackItem[] {
  const visible = steps.filter(step => step.end >= from - lead && step.start <= to)
  if (visible.length <= STEP_GROUP_THRESHOLD) return visible.map(step => ({ kind: 'step', step }))
  return groupStepsByIteration(visible).flatMap<TrackItem>(block => {
    if (!expanded.has(block.iteration)) return [{ kind: 'iteration', block }]
    const shown = block.steps.slice(0, MAX_EXPANDED_ITERATION_STEPS).map<TrackItem>(step => ({ kind: 'step', step }))
    return block.steps.length > MAX_EXPANDED_ITERATION_STEPS
      ? [...shown, { kind: 'capped', iteration: block.iteration, shown: MAX_EXPANDED_ITERATION_STEPS, total: block.steps.length }]
      : shown
  })
}

/**
 * The expanded iterations the track draws step by step in [from, to]: none
 * when the window has few enough steps that every step is drawn anyway, and
 * none outside the window.
 */
export function expandedIterationsShown(steps: readonly PlacedStep[], from: number, to: number, expanded: ReadonlySet<number>, lead = 0): number[] {
  if (expanded.size === 0) return []
  const visible = steps.filter(step => step.end >= from - lead && step.start <= to)
  if (visible.length <= STEP_GROUP_THRESHOLD) return []
  const inWindow = new Set(visible.map(step => step.row.iteration ?? 0))
  return [...expanded].filter(iteration => inWindow.has(iteration)).sort((a, b) => a - b)
}

/** Where an item sits on the track, as percentages of the window. */
export function trackPosition(start: number, end: number, from: number, to: number): { left: number; width: number } {
  const span = Math.max(1, to - from)
  const left = Math.max(0, Math.min(100, ((start - from) / span) * 100))
  const right = Math.max(left, Math.min(100, ((end - from) / span) * 100))
  return { left, width: right - left }
}

/** The window the lanes draw, on the load graphs' axis (sample times). */
export interface DeviceLaneWindow {
  from: number
  to: number
  startIndex: number
  endIndex: number
  /**
   * A sample closes its interval, so the first one drawn stands for the
   * interval before it: steps in that interval (lead before `from`) are
   * kept, drawn at the left edge.
   */
  lead: number
}

function sampleInterval(data: readonly MetricsHistoryPoint[]): number {
  const ends = data.map(point => point.timestampMs).filter((at): at is number => typeof at === 'number' && Number.isFinite(at))
  const gaps = ends.slice(1).map((end, index) => end - ends[index]).filter(gap => gap > 0).sort((a, b) => a - b)
  return gaps.length ? gaps[Math.floor(gaps.length / 2)] : 0
}

/** The time window the lanes draw: the timeline's zoom window, else the whole history. */
export function deviceLaneWindow(data: readonly MetricsHistoryPoint[], viewFrom: number | undefined, viewTo: number | undefined, startedAtMs: number | undefined): DeviceLaneWindow | null {
  const bounds = timelineTimeBounds(data)
  if (!bounds) return null
  const lead = sampleInterval(data)
  const whole = { from: bounds[0], to: bounds[1], startIndex: 0, endIndex: data.length - 1, lead }
  if (viewFrom === undefined && viewTo === undefined) return whole
  const origin = Number.isFinite(startedAtMs) ? startedAtMs! : bounds[0]
  const from = viewFrom === undefined ? bounds[0] : origin + viewFrom
  const to = viewTo === undefined ? bounds[1] : origin + viewTo
  if (from > bounds[1] || to < bounds[0]) return whole
  const window = timelineTimeWindow(data, Math.max(Math.min(origin, bounds[0]), from), Math.min(bounds[1], to), origin)
  if (!window) return whole
  return { from: data[window[0]].timestampMs!, to: data[window[1]].timestampMs!, startIndex: window[0], endIndex: window[1], lead }
}

/** A launch, crash or not-responding event on a lane. */
export interface DeviceEventMark {
  id: string
  at: number
  kind: 'launch' | 'crash' | 'not_responding'
  label: string
  step: PlacedStep
}

function launchText(step: PlacedStep): string {
  const launch = step.row.launch
  const mode = launch?.counted_as || launch?.mode
  const time = typeof launch?.launch_ms === 'number' ? ` ${Math.round(launch.launch_ms).toLocaleString()} ms` : ''
  return `${mode ? `${mode[0].toUpperCase()}${mode.slice(1)} launch` : 'Launch'}${time}`
}

/** The lane's markers: launches, crashes and not-responding events, by time. */
export function deviceEventMarks(steps: readonly PlacedStep[]): DeviceEventMark[] {
  const marks: DeviceEventMark[] = []
  for (const step of steps) {
    if (step.row.launch) marks.push({ id: `${step.row.event_id}:launch`, at: step.start, kind: 'launch', label: launchText(step), step })
    const kind = stepCrashKind(step.row)
    if (kind) {
      const notResponding = kind === 'app_not_responding'
      marks.push({ id: `${step.row.event_id}:crash`, at: step.end, kind: notResponding ? 'not_responding' : 'crash', label: `${notResponding ? 'App not responding' : step.row.crash?.closed_from_outside ? 'App closed' : 'App crash'}${step.row.background_crash && !step.row.has_crash ? ' (background app)' : ''} · ${step.row.name}`, step })
    }
  }
  return marks
}

/** The most device events the load graphs mark: crashes first, then launches. */
export const MAX_DEVICE_EVENT_OVERLAYS = 40

/** Device events as timeline overlays (kind device_event) on the load graphs. */
export function deviceEventOverlays(lanes: ReadonlyArray<{ lane: Pick<DeviceLane, 'id' | 'label'>; marks: readonly DeviceEventMark[] }>): TimelineOverlay[] {
  const all = lanes.flatMap(({ lane, marks }) => marks.map(mark => ({ lane, mark })))
  const rank = (kind: DeviceEventMark['kind']) => (kind === 'launch' ? 1 : 0)
  return all
    .sort((a, b) => rank(a.mark.kind) - rank(b.mark.kind) || a.mark.at - b.mark.at)
    .slice(0, MAX_DEVICE_EVENT_OVERLAYS)
    .sort((a, b) => a.mark.at - b.mark.at)
    .map(({ lane, mark }) => ({
      id: `device-${lane.id}-${mark.id}`,
      kind: 'device_event',
      start: mark.at,
      label: `${lane.label}: ${mark.label}`,
      tone: mark.kind === 'crash' ? 'danger' : mark.kind === 'not_responding' ? 'warning' : 'accent',
      ref: `device-step:${lane.id}\u0000${mark.step.row.event_id}`,
    }))
}

/** A run of steps under one network profile. */
export interface NetworkSegment { start: number; end: number; profile: string }

/** The network profile strip: consecutive steps under one profile merged; empty when no step names one. */
export function networkSegments(steps: readonly PlacedStep[]): NetworkSegment[] {
  if (!steps.some(step => step.row.network_profile)) return []
  const segments: NetworkSegment[] = []
  for (const step of steps) {
    const profile = step.row.network_profile || 'none'
    const last = segments[segments.length - 1]
    if (last && last.profile === profile) last.end = Math.max(last.end, step.end)
    else segments.push({ start: step.start, end: step.end, profile })
  }
  return segments
}

/** Where "Play from here" starts: a video segment and the offset in it. */
export interface VideoSeek {
  artifact: string
  /** Seconds from the segment's start. */
  offsetSeconds: number
  /** The segment's index is estimated (a device cloud's video) or the step was placed by time. */
  approximate: boolean
  /** How far the offset may be off, when known. */
  errorMs?: number
  byTime: boolean
}

/**
 * The video segments, in recorded order: by start time, so a renewed
 * session's recording follows the one before it, then by sequence within a
 * recording.
 */
function videoSegments(recordings: readonly DeviceEvidenceSession[]): DeviceEvidenceArtifactEntry[] {
  const segments = recordings.flatMap(recording => (recording.artifacts ?? []).filter(artifact => artifact.kind === 'device_video').map(artifact => ({ artifact, recording: recording.recording, at: Date.parse(artifact.started_at ?? '') })))
  return segments.sort((a, b) => {
    if (Number.isFinite(a.at) && Number.isFinite(b.at) && a.at !== b.at) return a.at - b.at
    return a.recording === b.recording ? a.artifact.sequence - b.artifact.sequence : a.recording.localeCompare(b.recording)
  }).map(item => item.artifact)
}

/**
 * The video position of a step: its entry in the segment index when the
 * step names its recording and order, else by its start inside a
 * segment's recorded span (both on the generator clock).
 */
export function videoSeekForStep(row: DeviceStepRow, recordings: readonly DeviceEvidenceSession[]): VideoSeek | undefined {
  if (row.recording && row.step) {
    const recording = recordings.find(item => item.recording === row.recording)
    // A step retried across a cut is in both clips: the later one holds the attempt it ended with.
    for (const segment of videoSegments(recording ? [recording] : []).reverse()) {
      const entry = segment.index?.find(item => item.step === row.step)
      if (entry) return { artifact: segment.name, offsetSeconds: Math.max(0, entry.offset_ms) / 1000, approximate: Boolean(segment.index_approximate), errorMs: segment.index_error_ms, byTime: false }
    }
  }
  const start = stepStartedAt(row)
  if (start === undefined) return undefined
  const candidates = row.recording ? recordings.filter(item => item.recording === row.recording) : recordings
  for (const segment of videoSegments(candidates)) {
    const from = Date.parse(segment.started_at ?? '')
    const to = Date.parse(segment.ended_at ?? '')
    if (Number.isFinite(from) && Number.isFinite(to) && start >= from && start <= to) {
      return { artifact: segment.name, offsetSeconds: (start - from) / 1000, approximate: true, errorMs: segment.index_error_ms, byTime: true }
    }
  }
  return undefined
}

/** The lane's recorded video segments, in order. */
export function laneVideoSegments(lane: Pick<DeviceLane, 'recordings'>): DeviceEvidenceArtifactEntry[] {
  return videoSegments(lane.recordings)
}

/**
 * The history points with each device's step UI time per interval
 * (`device:ui_ms:<label>`): the mean UI time of the steps that started in the
 * interval each point closes. Points carry their interval's end. As in the
 * step tables, a failed step has no UI time, and a launch step's is its
 * launch time (none when the launch was not counted).
 */
export function withDeviceUiTime(points: readonly MetricsHistoryPoint[], lanes: ReadonlyArray<{ label: string; steps: readonly PlacedStep[] }>): MetricsHistoryPoint[] {
  const withSteps = lanes.filter(lane => lane.steps.length > 0)
  if (!withSteps.length || !points.length) return points as MetricsHistoryPoint[]
  const timed = points.map((point, index) => ({ point, index, at: point.timestampMs })).filter(item => typeof item.at === 'number' && Number.isFinite(item.at) && item.point.resourceSampleOnly !== 1)
  const values = new Map<number, Record<string, number>>()
  for (const lane of withSteps) {
    const key = deviceSeriesKey('ui_ms', lane.label)
    let cursor = 0
    for (let i = 0; i < timed.length; i++) {
      const end = timed[i].at!
      const start = i > 0 ? timed[i - 1].at! : -Infinity
      let sum = 0
      let count = 0
      while (cursor < lane.steps.length && lane.steps[cursor].start <= end) {
        const step = lane.steps[cursor]
        const time = step.row.launch ? step.row.launch.launch_ms : step.row.ui_ms
        if (step.start > start && step.row.success && typeof time === 'number') {
          sum += time
          count += 1
        }
        cursor += 1
      }
      if (count > 0) {
        const entry = values.get(timed[i].index) ?? {}
        entry[key] = Math.round((sum / count) * 10) / 10
        values.set(timed[i].index, entry)
      }
    }
  }
  if (!values.size) return points as MetricsHistoryPoint[]
  return points.map((point, index) => {
    const entry = values.get(index)
    return entry ? { ...point, ...entry } : point
  })
}

/** The lane's sparklines: CPU and memory by default, battery or frames from the menu. */
export type LaneMetricView = 'cpu_memory' | 'battery' | 'frames'

/** Each view's sparklines, and the phrase that names its samples ("No CPU and memory samples …"). */
export const LANE_METRIC_VIEWS: Record<LaneMetricView, { label: string; samples: string; series: Array<{ metric: DeviceHistoryMetric; name: string; unit: string; color: string }> }> = {
  cpu_memory: { label: 'CPU and memory', samples: 'CPU and memory', series: [{ metric: 'cpu_pct', name: 'CPU', unit: '%', color: 'var(--chart-1)' }, { metric: 'mem_pss_mb', name: 'Memory (PSS)', unit: 'MB', color: 'var(--chart-3)' }] },
  battery: { label: 'Battery', samples: 'battery', series: [{ metric: 'battery_pct', name: 'Battery', unit: '%', color: 'var(--chart-2)' }, { metric: 'battery_temp_c', name: 'Battery temperature', unit: '°C', color: 'var(--chart-5)' }] },
  frames: { label: 'Frames', samples: 'frame', series: [{ metric: 'janky_frames_pct', name: 'Janky frames', unit: '%', color: 'var(--chart-4)' }, { metric: 'frame_p90_ms', name: 'Frame time P90', unit: 'ms', color: 'var(--chart-6)' }] },
}

const isIOSSession = (session: Pick<DeviceSession, 'platform'>) => session.platform?.toLowerCase() === 'ios'

/**
 * The view the lanes open on until one is chosen: CPU and memory. An iPad or
 * iPhone has no source for them, so a run with such a session opens on the
 * first view any lane has samples of, and on battery when only iOS sessions
 * ran and none has any.
 */
export function defaultLaneMetricView(lanes: readonly Pick<DeviceLane, 'label' | 'session'>[], points: readonly MetricsHistoryPoint[]): LaneMetricView {
  const sessions = lanes.flatMap(lane => (lane.session ? [lane.session] : []))
  if (!sessions.some(isIOSSession)) return 'cpu_memory'
  const sampled = (Object.keys(LANE_METRIC_VIEWS) as LaneMetricView[]).find(view => {
    const keys = lanes.flatMap(lane => LANE_METRIC_VIEWS[view].series.map(item => deviceSeriesKey(item.metric, lane.session?.device_label || lane.label)))
    return points.some(point => keys.some(key => typeof point[key] === 'number'))
  })
  return sampled ?? (sessions.every(isIOSSession) ? 'battery' : 'cpu_memory')
}

/**
 * Why a lane's sparkline is empty in the window: no samples, or, when the
 * window's device summaries counted skipped sampling ticks and the device
 * gave no CPU or memory sample in it, that the device was busy with steps.
 * A device that was sampled has no battery or frame source for another
 * reason, so its skipped ticks do not explain those views.
 */
export function laneSamplesEmptyText(view: LaneMetricView, points: readonly MetricsHistoryPoint[], deviceLabel: string, session?: Pick<DeviceSession, 'platform' | 'metric_sources' | 'device_kind'>): string {
  // An iPad or iPhone says which metrics it has no source for, which no busy step explains.
  if (session && isIOSSession(session)) {
    const { samples, series } = LANE_METRIC_VIEWS[view]
    const reasons = series.map(item => session.metric_sources?.[item.metric]?.unavailable)
    // Each metric is named when their reasons differ.
    if (reasons.every(Boolean)) return new Set(reasons).size === 1 ? `No ${samples} samples: ${reasons[0]}.` : `No ${samples} samples. ${series.map((item, index) => `${item.name}: ${reasons[index]}`).join('. ')}.`
    // A session that sampled lists a source, or why not, for each metric.
    if (!session.metric_sources && session.device_kind) return `No ${samples} samples: device metrics were off for this session.`
  }
  const key = deviceSeriesKey('skipped_ticks', deviceLabel)
  const sampled = LANE_METRIC_VIEWS.cpu_memory.series.map(item => deviceSeriesKey(item.metric, deviceLabel))
  let skipped = 0
  for (const point of points) {
    if (sampled.some(seriesKey => typeof point[seriesKey] === 'number')) {
      skipped = 0
      break
    }
    const value = point[key]
    if (typeof value === 'number' && Number.isFinite(value) && value > 0) skipped += value
  }
  const samples = LANE_METRIC_VIEWS[view].samples
  return skipped > 0
    ? `No ${samples} samples in this window: the device was busy with steps (${skipped.toLocaleString()} sampling ${skipped === 1 ? 'tick' : 'ticks'} skipped).`
    : `No ${samples} samples for this device in this window.`
}

/** Until when a run's video, screenshots and device logs are shown, in a sentence; '' when the server gave no date. */
export function deviceEvidenceExpiryText(what: string, expiresAt: string | undefined): string {
  if (!expiresAt || !(Date.parse(expiresAt) > 0)) return ''
  return `${what} is kept until ${formatDateTime(expiresAt)}, then deleted. Download it before then to keep it.`
}
