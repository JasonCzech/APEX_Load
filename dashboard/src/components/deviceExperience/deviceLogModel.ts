import type { DeviceEvidenceArtifactEntry, DeviceEvidenceSession, DeviceLogInfo, DeviceLogRow } from '../../types'
import { stepStartedAt, type PlacedStep } from './deviceLaneModel'

// The device log viewer's model (MP4.3): a lane's kept device logs and why
// any were left out, the log route's query (the server parses each line and
// applies the filters), and the mapping between a line's time and the run's
// timeline. A line's time maps only with a measured
// device clock offset: device time minus the offset is generator time, the
// clock the steps and the load metrics use.

export type DeviceLogLevel = 'V' | 'D' | 'I' | 'W' | 'E' | 'F'

/** The levels a viewer filters by: at least this level. */
export const DEVICE_LOG_LEVEL_FILTERS: ReadonlyArray<{ value: string; label: string }> = [
  { value: '', label: 'All levels' },
  { value: 'debug', label: 'Debug and above' },
  { value: 'info', label: 'Info and above' },
  { value: 'warn', label: 'Warnings and above' },
  { value: 'error', label: 'Errors and fatal' },
  { value: 'fatal', label: 'Fatal only' },
]

export const DEVICE_LOG_LEVEL_NAMES: Record<DeviceLogLevel, string> = { V: 'Verbose', D: 'Debug', I: 'Info', W: 'Warning', E: 'Error', F: 'Fatal' }

/** The server's page bounds: 500 rows by default, at most 2000. */
export const DEVICE_LOG_PAGE_ROWS = 500
export const MAX_DEVICE_LOG_PAGE_ROWS = 2000
/** The server's bound on the text filter, in UTF-8 bytes. */
export const MAX_DEVICE_LOG_QUERY_BYTES = 256

export interface DeviceLogFilters {
  /** A DEVICE_LOG_LEVEL_FILTERS value ('' for all). */
  level: string
  query: string
  appOnly: boolean
}

export const NO_DEVICE_LOG_FILTERS: DeviceLogFilters = { level: '', query: '', appOnly: false }

export interface DeviceLogPage {
  /** The log among the session's, by its artifact name (the first when absent). */
  log?: string
  /** An absolute window on the generator clock, in epoch milliseconds. */
  fromAt?: number
  toAt?: number
  cursor?: string
  limit?: number
  /** A line every filter lets through (a crash the viewer jumps to). */
  includeLine?: number
}

/** The text filter cut to the server's bound (whole characters). */
export function boundedDeviceLogQuery(query: string): string {
  const encoder = new TextEncoder()
  let out = ''
  for (const char of query) {
    if (encoder.encode(out + char).length > MAX_DEVICE_LOG_QUERY_BYTES) break
    out += char
  }
  return out
}

/** The log route's query string for a page under the filters. */
export function deviceLogQueryString(filters: DeviceLogFilters, page: DeviceLogPage = {}): string {
  const params = new URLSearchParams()
  if (page.log) params.set('log', page.log)
  if (typeof page.fromAt === 'number' && Number.isFinite(page.fromAt)) params.set('from_at', String(Math.max(0, Math.round(page.fromAt))))
  if (typeof page.toAt === 'number' && Number.isFinite(page.toAt)) params.set('to_at', String(Math.max(0, Math.round(Math.max(page.toAt, page.fromAt ?? page.toAt)))))
  if (filters.level) params.set('level', filters.level)
  const query = boundedDeviceLogQuery(filters.query.trim())
  if (query) params.set('q', query)
  if (filters.appOnly) params.set('app_only', 'true')
  if (page.cursor) params.set('cursor', page.cursor)
  if (typeof page.includeLine === 'number' && page.includeLine >= 1) params.set('include_line', String(Math.floor(page.includeLine)))
  const limit = Math.min(MAX_DEVICE_LOG_PAGE_ROWS, Math.max(1, Math.floor(page.limit ?? DEVICE_LOG_PAGE_ROWS)))
  if (limit !== DEVICE_LOG_PAGE_ROWS) params.set('limit', String(limit))
  return params.toString()
}

/** The device clock offset in milliseconds, when the log has one. */
export function deviceLogOffsetMs(info: DeviceLogInfo | undefined): number | undefined {
  const offset = info?.clock_offset_ms
  return typeof offset === 'number' && Number.isFinite(offset) && typeof info?.device_utc_offset_minutes === 'number' ? offset : undefined
}

/** A device instant on the generator clock (epoch ms): device time minus the offset. */
export function deviceTimeOnGeneratorClock(deviceTime: string | undefined, offsetMs: number | undefined): number | undefined {
  if (!deviceTime || typeof offsetMs !== 'number' || !Number.isFinite(offsetMs)) return undefined
  const device = Date.parse(deviceTime)
  return Number.isFinite(device) ? device - offsetMs : undefined
}

/** A row's time on the generator clock (epoch ms): the server's, else its device time mapped by the offset. */
export function deviceLogRowAtMs(row: Pick<DeviceLogRow, 'at' | 'device_time'>, info?: DeviceLogInfo): number | undefined {
  const at = row.at ? Date.parse(row.at) : NaN
  if (Number.isFinite(at)) return at
  return deviceTimeOnGeneratorClock(row.device_time, deviceLogOffsetMs(info))
}

/**
 * How a log's clock maps, in words, for its header. linkable false (the
 * server placed no line: none parsed, or every time was implausible) says
 * so even when an offset was measured.
 */
export function deviceLogClockNote(info: DeviceLogInfo | undefined, linkable?: boolean): string {
  const offset = deviceLogOffsetMs(info)
  if (offset === undefined) {
    const why = info?.clock_unavailable ? ` (${info.clock_unavailable})` : ''
    return `No device clock offset was measured${why}, so the log is shown with the device's own times and is not linked to the timeline.`
  }
  if (linkable === false) {
    return 'The device clock offset was measured, but no line of this log could be placed on the timeline (no line has a time it reads, or every time is far outside the session), so the log is not linked to the timeline.'
  }
  const error = typeof info?.clock_offset_error_ms === 'number' ? ` ± ${Math.round(info.clock_offset_error_ms).toLocaleString()} ms` : ''
  const seconds = Math.abs(offset) / 1000
  const direction = offset === 0 ? 'in step with' : offset > 0 ? 'ahead of' : 'behind'
  const amount = offset === 0 ? '' : `${seconds.toLocaleString(undefined, { maximumFractionDigits: 3 })} s `
  return `The device clock was ${amount}${direction} the load generator's${error}; line times are mapped onto the generator clock with it.`
}

/** The viewer's time zone name, for the times shown. */
export function viewerTimeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'local time'
  } catch {
    return 'local time'
  }
}

/** A lane's kept device logs, in the order they started (one per device session, more after a renewal). */
export function laneDeviceLogs(recordings: readonly DeviceEvidenceSession[]): DeviceEvidenceArtifactEntry[] {
  const logs = recordings.flatMap(session => (session.artifacts ?? []).filter(artifact => artifact.kind === 'device_log'))
  return logs.sort((a, b) => (Date.parse(a.started_at ?? '') || 0) - (Date.parse(b.started_at ?? '') || 0) || a.name.localeCompare(b.name))
}

/** Why a lane's device logs were left out: counts by reason code. */
export function laneDeviceLogOmissions(recordings: readonly DeviceEvidenceSession[]): Record<string, number> {
  const out: Record<string, number> = {}
  for (const session of recordings) {
    for (const [reason, count] of Object.entries(session.omitted?.device_log ?? {})) {
      if (Number.isFinite(count) && count > 0) out[reason] = (out[reason] ?? 0) + count
    }
  }
  return out
}

/** How many of a lane's device logs were left out. */
export function laneDeviceLogOmitted(recordings: readonly DeviceEvidenceSession[]): number {
  return Object.values(laneDeviceLogOmissions(recordings)).reduce((total, count) => total + count, 0)
}

/** Why the lane's device log could not be read, from its session record (crash_log_unavailable). */
export function laneDeviceLogUnreadable(recordings: readonly DeviceEvidenceSession[]): string | undefined {
  for (const session of recordings) {
    const reason = session.record?.crash_log_unavailable
    if (typeof reason === 'string' && reason.trim()) return reason.trim()
  }
  return undefined
}

const OMISSION_WORDS: Record<string, string> = {
  log_unreadable: 'the device log could not be read',
  handoff_failed: 'it could not be handed to the run archive',
  session_limit: 'the archive lists no more device sessions',
  archive_quota: 'the run archive had no room left for it',
  run_byte_limit: 'the run reached its device evidence size limit',
  artifact_limit: 'the run reached its device evidence file limit',
  artifact_too_large: 'it was too large',
  transfer_failed: 'it could not be fetched from its load generator',
  source_unavailable: 'its load generator could not be reached',
  sessions_unavailable: 'its load generator’s session list could not be fetched',
  invalid_artifact: 'it failed its checks',
  no_archive: 'the run had no archive',
  retention_expired: 'it is past its retention',
  safe_export: 'safe exports leave it out',
}

/** Why a lane's device logs were not kept, in words. */
export function deviceLogOmissionText(reasons: Record<string, number>, unreadable?: string): string {
  const parts = Object.keys(reasons).sort().map(reason => {
    // An iPad's or iPhone's log is never kept: that is not a failed read.
    if (reason === 'log_unreadable' && unreadable?.startsWith("an iPad's or iPhone's log")) return unreadable
    const words = OMISSION_WORDS[reason] ?? `left out (${reason})`
    return reason === 'log_unreadable' && unreadable ? `${words}: ${unreadable}` : words
  })
  return parts.length > 0 ? parts.join('; ') : 'no reason was recorded'
}

/** The recording a device log's artifact name belongs to. */
export function deviceLogRecording(name: string): string | undefined {
  return /^device_log_([0-9a-f]{32})_\d{5}\.txt$/.exec(name)?.[1]
}

/**
 * The log a focus on a step belongs in: among the logs of the step's own
 * recording (several when its session's log was taken in parts), the last
 * that started at or before the step; else, by time, the last log that
 * started at or before it; else the current one.
 */
export function deviceLogForFocus(logs: readonly DeviceEvidenceArtifactEntry[], current: string | undefined, recording: string | undefined, atMs: number | undefined): string | undefined {
  const lastStartedBy = (candidates: readonly DeviceEvidenceArtifactEntry[]) => {
    if (typeof atMs !== 'number') return candidates[0]?.name
    let found: string | undefined = candidates[0]?.name
    for (const log of candidates) {
      const started = Date.parse(log.started_at ?? '')
      if (Number.isFinite(started) && started <= atMs) found = log.name
    }
    return found
  }
  if (recording) {
    const own = logs.filter(log => deviceLogRecording(log.name) === recording)
    if (own.length > 0) return lastStartedBy(own)
  }
  if (typeof atMs === 'number' && logs.some(log => Number.isFinite(Date.parse(log.started_at ?? '')))) return lastStartedBy(logs)
  return current ?? logs[0]?.name
}

/**
 * The step a log time falls in: the last step that started at or before
 * it (a step's lines follow its start, its preparation included, so its
 * own start counts, not where the lane draws it); none before the first
 * step.
 */
export function stepAtTime(steps: readonly PlacedStep[], atMs: number): PlacedStep | undefined {
  let found: PlacedStep | undefined
  let foundAt = -Infinity
  for (const step of steps) {
    const started = stepStartedAt(step.row) ?? step.start
    if (started <= atMs && started >= foundAt) {
      found = step
      foundAt = started
    }
  }
  return found
}

/** Whether a crash excerpt's line is the log's crash line (whose text the server cuts to 240 characters). */
function sameCrashLine(excerptLine: string, crashText: string): boolean {
  const text = crashText.trim()
  return text.length > 0 && excerptLine.trim().startsWith(text)
}

/**
 * The step a crash line of the log belongs to: the crashed step whose
 * excerpt holds that line (an event found before a step began belongs to
 * that step, though its time is before it), else the step at its time.
 */
export function stepForLogTime(steps: readonly PlacedStep[], atMs: number | undefined, crashText?: string): PlacedStep | undefined {
  if (crashText) {
    const crashed = steps.find(step => step.row.has_crash && (step.row.crash?.lines ?? []).some(line => sameCrashLine(line, crashText)))
    if (crashed) return crashed
  }
  return typeof atMs === 'number' && Number.isFinite(atMs) ? stepAtTime(steps, atMs) : undefined
}

/** The log's crash line that a step's crash excerpt holds, by its text. */
export function crashLineForExcerpt<T extends { line: number; text: string }>(crashes: readonly T[], lines: readonly string[] | undefined): T | undefined {
  if (!lines?.length) return undefined
  return crashes.find(crash => lines.some(line => sameCrashLine(line, crash.text)))
}

/**
 * The zoom window (milliseconds from the run's start) that shows a step: one
 * of the given width (the window's own by default), centred on the step's
 * start, when the window shown does not reach it; undefined when it does, or
 * the timeline is not zoomed.
 */
export function stepZoomWindow(step: PlacedStep, origin: number, from: number | undefined, to: number | undefined, zoomWidth?: number): { from: number; to: number } | undefined {
  if (typeof from !== 'number' || typeof to !== 'number' || !(to > from)) return undefined
  const start = step.start - origin
  const end = step.end - origin
  if (end >= from && start <= to) return undefined
  const width = typeof zoomWidth === 'number' && zoomWidth > 0 ? zoomWidth : to - from
  const next = Math.max(0, Math.round(start - width / 2))
  return { from: next, to: next + width }
}

/** Lines shown before a crash a page jumps to. */
export const CRASH_CONTEXT_LINES = 20

/**
 * Where a list scrolls to show a row just below its sticky header: the
 * row's offset in the list's content (the header included) less the
 * header's height.
 */
export function rowScrollTop(rowOffset: number, headerHeight: number): number {
  return Math.max(0, rowOffset - headerHeight)
}

/** The index of the first row at or after a time (rows without one are skipped); -1 for none. */
export function firstRowAtOrAfter(rows: readonly DeviceLogRow[], atMs: number, info?: DeviceLogInfo): number {
  return rows.findIndex(row => {
    const at = deviceLogRowAtMs(row, info)
    return at !== undefined && at >= atMs
  })
}

/**
 * The rows that are lines of a step's crash excerpt (the excerpt keeps the
 * log's own lines, scrubbed alike), matched by text: this links a crash to
 * its log lines with no clock offset.
 */
export function crashExcerptRows(rows: readonly DeviceLogRow[], lines: readonly string[] | undefined): Set<number> {
  const wanted = new Set((lines ?? []).map(line => line.trim()).filter(Boolean))
  const out = new Set<number>()
  if (wanted.size === 0) return out
  for (const row of rows) if (wanted.has(row.text.trim())) out.add(row.line)
  return out
}

/**
 * A row's time in the viewer: on the run's timeline when the log maps it,
 * else the line's own device time, marked as the device's.
 */
export function deviceLogRowTime(row: DeviceLogRow, info: DeviceLogInfo | undefined, origin: number | undefined, clock: boolean): { atMs?: number; text: string } {
  const atMs = deviceLogRowAtMs(row, info)
  if (atMs !== undefined) return { atMs, text: formatDeviceLogTime(atMs, origin, clock) }
  if (row.local_time) return { text: `${row.local_time} (device)` }
  if (row.device_time) return { text: `${row.device_time} (device)` }
  return { text: '' }
}

/** The size of a log in words. */
export function deviceLogSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 1024) return `${Math.max(0, Math.round(bytes || 0)).toLocaleString()} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toLocaleString(undefined, { maximumFractionDigits: 1 })} KiB`
  return `${(bytes / 1024 / 1024).toLocaleString(undefined, { maximumFractionDigits: 1 })} MiB`
}

/**
 * A log line's time to the millisecond (log lines come many a second): the
 * viewer's local time of day on a clock axis, else elapsed from the run's
 * start ("1:05.250", "-0:00.400" before it).
 */
export function formatDeviceLogTime(atMs: number, origin: number | undefined, clock: boolean, timeZone?: string): string {
  if (!Number.isFinite(atMs)) return ''
  if (clock || typeof origin !== 'number' || !Number.isFinite(origin)) {
    const time = new Date(atMs).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23', timeZone })
    return `${time}.${String(Math.floor(((atMs % 1000) + 1000) % 1000)).padStart(3, '0')}`
  }
  const elapsed = Math.round(atMs - origin)
  const magnitude = Math.abs(elapsed)
  const totalSeconds = Math.floor(magnitude / 1000)
  const hours = Math.floor(totalSeconds / 3600)
  const minutes = Math.floor((totalSeconds % 3600) / 60)
  const seconds = String(totalSeconds % 60).padStart(2, '0')
  const millis = String(magnitude % 1000).padStart(3, '0')
  const text = hours > 0 ? `${hours}:${String(minutes).padStart(2, '0')}:${seconds}.${millis}` : `${minutes}:${seconds}.${millis}`
  return elapsed < 0 ? `-${text}` : text
}
