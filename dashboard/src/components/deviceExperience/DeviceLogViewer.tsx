import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useVirtualizer } from '@tanstack/react-virtual'

import type { DeviceEvidenceArtifactEntry, DeviceLogRow, DeviceSessionLog } from '../../types'
import { getErrorMessage } from '../../utils/errorUtils'
import { reportTime } from '../runReport/metricVocabulary'
import DesktopApiResourceLink from '../DesktopApiResourceLink'
import { deviceArtifactCrossOrigin, deviceArtifactNeedsFetch, deviceArtifactPath, deviceArtifactUrl, deviceExperienceApi } from './deviceExperienceApi'
import {
  crashExcerptRows,
  crashLineForExcerpt,
  rowScrollTop,
  CRASH_CONTEXT_LINES,
  deviceLogClockNote,
  deviceLogForFocus,
  deviceLogOffsetMs,
  deviceLogQueryString,
  deviceLogRowTime,
  deviceLogSize,
  firstRowAtOrAfter,
  viewerTimeZone,
  DEVICE_LOG_LEVEL_FILTERS,
  DEVICE_LOG_LEVEL_NAMES,
  MAX_DEVICE_LOG_QUERY_BYTES,
  NO_DEVICE_LOG_FILTERS,
  type DeviceLogFilters,
  type DeviceLogLevel,
} from './deviceLogModel'

/** Rows past this many are virtualized (a short page renders whole). */
const VIRTUALIZE_ROWS = 200
const ROW_HEIGHT = 20
/** A step's log is shown from just before it starts. */
const FOCUS_LEAD_MS = 1000
/** Lines longer than this can be expanded to wrap. */
const LONG_LINE_CHARS = 160
/** The most of a line its hover title shows. */
const MAX_TITLE_CHARS = 4096
/** The longest a busy (429) read waits before its one retry. */
const MAX_BUSY_RETRY_WAIT_MS = 5000
/** Pages a step focus reads on, at most, when its page ends before the step's start. */
const MAX_FOCUS_PAGES = 3

/**
 * What the area asks the viewer to show: a step selected on its lane, the
 * timeline or the step panel. The viewer switches to the log of the step's
 * device session (by its recording, else by time), shows it from just
 * before the step's start when the log is linked to the timeline, and marks
 * the step's crash excerpt's lines. A step selected from the log itself
 * sends no focus: the log stays where it is.
 */
export interface DeviceLogFocus {
  atMs?: number
  recording?: string
  crashLines?: string[]
  nonce: number
}

interface Props {
  testId: string
  laneLabel: string
  sessionKey: string
  /** The lane's kept device logs (from the device sessions list). */
  logs: DeviceEvidenceArtifactEntry[]
  /** Logs the archive left out (by the device evidence limits). */
  omitted: number
  /** Why the logs were left out, in words (shown when none was kept). */
  omittedText?: string
  canRead: boolean
  expired?: boolean
  evidenceLoading?: boolean
  evidenceUnavailable?: boolean
  origin?: number
  clock?: boolean
  focus?: DeviceLogFocus
  /**
   * A row's time was chosen, or a crash jumped to: the area selects the
   * lane's step at that time (for a crash, the crashed step whose excerpt
   * holds the crash line's text).
   */
  onSelectTime?: (atMs: number | undefined, crashText?: string) => void
}

/** One page read: where it starts, and what to scroll to once it is loaded. */
interface PageRequest {
  fromAt?: number
  cursor?: string
  includeLine?: number
  append?: boolean
  /** The line to scroll to and mark. */
  target?: number
  /** Scroll to the first line at or after this time (epoch ms). */
  focusAt?: number
  /** Set on the last request once it was sent. */
  read?: boolean
  /** Pages a focus read on by itself so far. */
  autoPages?: number
  /** A focused crashed step's excerpt lines, sought by text if the log cannot be placed. */
  crashLines?: string[]
}

interface LoadState {
  status: 'idle' | 'loading' | 'ready' | 'error'
  data?: DeviceSessionLog
  rows: DeviceLogRow[]
  error?: string
  target?: number
  /** The page did not start at line 1 (a window, cursor or jump). */
  moved?: boolean
  /**
   * Where a focus's pages ended: 'after' (the step starts after the lines
   * shown, more can be read), 'none' (no line at or after it matches).
   */
  focusMissed?: 'after' | 'none'
  /** Bumped when the target is to be scrolled to: a new page, a focus, a jump; not a Load more. */
  scrollNonce?: number
}

const IDLE: LoadState = { status: 'idle', rows: [] }
const FROM_THE_START: PageRequest = {}

function readError(caught: unknown): string {
  const status = (caught as { status?: unknown } | null)?.status
  if (status === 403) return 'The device log needs editor access.'
  if (status === 410) return 'This device log is past its retention.'
  if (status === 429) return 'Too many archive reads are in flight; try again in a moment.'
  return getErrorMessage(caught, 'The device log could not be loaded.')
}

/** How long to wait before a busy (429) read is asked again: Retry-After, capped; undefined for other failures. */
function busyWaitMs(caught: unknown): number | undefined {
  const failure = caught as { status?: unknown; retryAfterSeconds?: unknown } | null
  if (failure?.status !== 429) return undefined
  const seconds = typeof failure.retryAfterSeconds === 'number' && Number.isFinite(failure.retryAfterSeconds) ? failure.retryAfterSeconds : 2
  return Math.min(MAX_BUSY_RETRY_WAIT_MS, Math.max(0, seconds * 1000))
}

function waitUnlessAborted(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise(resolve => {
    const timer = setTimeout(resolve, ms)
    signal.addEventListener('abort', () => { clearTimeout(timer); resolve() }, { once: true })
  })
}

/** A page that shows a crash line, with some lines before it, whatever the filters. */
function crashJump(line: number): PageRequest {
  return { cursor: String(Math.max(1, line - CRASH_CONTEXT_LINES)), includeLine: line, target: line }
}

/** The page request that keeps a page's place when the filters change: its window, or its jump. */
function samePlace(request: PageRequest): PageRequest {
  if (request.fromAt !== undefined) return { fromAt: request.fromAt, focusAt: request.focusAt }
  if (request.includeLine !== undefined) return { cursor: request.cursor, includeLine: request.includeLine, target: request.target }
  return {}
}

/** A failed download's text for a device log. */
function logDownloadError(message: string): string {
  // The status as the fetch fallback ("(403 …)") or the native save
  // ("returned 403 …") words it.
  if (/\b403\b/.test(message)) return 'The device log needs editor access.'
  if (/\b410\b/.test(message)) return 'This device log is past its retention.'
  return message
}

function crashLabel(kind: string): string {
  return kind === 'app_not_responding' ? 'Not responding' : kind === 'native_crash' ? 'Native crash' : 'Crash'
}

/**
 * The whole scrubbed log from the editor-only artifact route: a download
 * link in a browser (opened in a new tab when the API is on another origin,
 * where a browser ignores download); on the desktop app (whose API
 * capability a link cannot carry) the shared desktop resource link saves it
 * through the native bridge.
 */
function DeviceLogDownload({ testId, name }: { testId: string; name: string }) {
  const [error, setError] = useState('')
  if (deviceArtifactNeedsFetch()) {
    return (
      <>
        <DesktopApiResourceLink className="btn btn-sm btn-ghost" href={deviceArtifactPath(testId, name)} filename={name} mode="download" onError={message => setError(logDownloadError(message))}>Download</DesktopApiResourceLink>
        {error && <span className="device-log-note" role="alert">{error}</span>}
      </>
    )
  }
  const otherOrigin = deviceArtifactCrossOrigin() !== undefined
  return (
    <a className="btn btn-sm btn-ghost" href={deviceArtifactUrl(testId, name)} download={name} target={otherOrigin ? '_blank' : undefined} rel={otherOrigin ? 'noopener noreferrer' : undefined}>
      Download
    </a>
  )
}

/**
 * A lane's device log (MP4.3): collapsed until opened, then read a page at
 * a time from the server, which filters by level, text and the app's
 * process. Crash lines are marked and listed in a jump menu; a line the
 * log's writer added (where lines were left out) is shown as a marker.
 * With a measured device clock offset each line's time is on the run's
 * timeline: choosing it selects the step at that time, and selecting a step
 * shows the log from that step.
 */
export default function DeviceLogViewer({ testId, laneLabel, sessionKey, logs, omitted, omittedText, canRead, expired = false, evidenceLoading = false, evidenceUnavailable = false, origin, clock = false, focus, onSelectTime }: Props) {
  const [open, setOpen] = useState(false)
  const [logName, setLogName] = useState<string | undefined>(undefined)
  const [filters, setFilters] = useState<DeviceLogFilters>(NO_DEVICE_LOG_FILTERS)
  const [draftQuery, setDraftQuery] = useState('')
  const [request, setRequest] = useState<PageRequest>(FROM_THE_START)
  const [state, setState] = useState<LoadState>(IDLE)
  const [highlight, setHighlight] = useState<Set<number>>(new Set())
  const [expanded, setExpanded] = useState<Set<number>>(new Set())
  const [crashChoice, setCrashChoice] = useState('')
  // A focused crashed step's excerpt lines, for a log with no clock: its
  // crash line is looked up once the log's page (and crash list) is in.
  const [crashSeek, setCrashSeek] = useState<string[] | undefined>(undefined)
  const controller = useRef<AbortController | null>(null)
  const listRef = useRef<HTMLDivElement | null>(null)
  const headerRef = useRef<HTMLDivElement | null>(null)
  // Logs the server placed no line of (linkable false): a focus sends no window.
  const unplaced = useRef<Set<string>>(new Set())
  const readRef = useRef<((page: PageRequest) => void) | null>(null)
  const lastRequest = useRef<PageRequest>(FROM_THE_START)
  const appliedFocus = useRef<number | undefined>(undefined)
  const readable = canRead && !expired && !evidenceLoading && !evidenceUnavailable && logs.length > 0
  const current = logs.find(log => log.name === logName) ?? logs[0]
  const currentName = current?.name
  const rowsRef = useRef<DeviceLogRow[]>([])

  useEffect(() => () => controller.current?.abort(), [])

  const read = useCallback((page: PageRequest) => {
    if (!currentName) return
    controller.current?.abort()
    const reading = new AbortController()
    controller.current = reading
    lastRequest.current = { ...page, read: true }
    // A new page drops the old one's rows; its data stays for the log's
    // crash list (the notes, footer and cursor show for a ready page only).
    setState(previous => page.append
      ? { ...previous, status: 'loading', error: undefined }
      : { status: 'loading', rows: [], data: previous.data, moved: previous.moved, scrollNonce: previous.scrollNonce })
    const query = deviceLogQueryString(filters, { log: currentName, fromAt: page.fromAt, cursor: page.cursor, includeLine: page.includeLine })
    // A busy answer (the caller's archive reads are all in flight) is asked
    // again once, after the server's Retry-After.
    deviceExperienceApi.log(testId, sessionKey, query, reading.signal)
      .catch(async caught => {
        const wait = busyWaitMs(caught)
        if (wait === undefined || reading.signal.aborted) throw caught
        await waitUnlessAborted(wait, reading.signal)
        return deviceExperienceApi.log(testId, sessionKey, query, reading.signal)
      })
      .then(data => {
        if (reading.signal.aborted) return
        // A log none of whose lines could be placed: the server read it
        // from line 1 (no window), so a focus is no further on; a crashed
        // step's crash line is sought by its text instead.
        const unlinked = !data.linkable
        if (unlinked) unplaced.current.add(currentName)
        if (unlinked && page.fromAt !== undefined && page.crashLines?.length) setCrashSeek(page.crashLines)
        // A focus whose page ends before the step's start reads on, a few
        // pages at most (logcat can write hundreds of lines a second).
        const focusAt = unlinked ? undefined : page.focusAt
        const reached = focusAt === undefined || page.target !== undefined || firstRowAtOrAfter(data.rows, focusAt, data.log.info) >= 0
        const readOn = !reached && Boolean(data.next_cursor) && (page.autoPages ?? 0) < MAX_FOCUS_PAGES
        setState(previous => {
          const rows = page.append ? [...previous.rows, ...data.rows] : data.rows
          let target = page.target ?? (page.append ? previous.target : undefined)
          if (page.target === undefined && focusAt !== undefined) {
            const index = firstRowAtOrAfter(rows, focusAt, data.log.info)
            target = index >= 0 ? rows[index].line : undefined
          }
          const moved = page.append ? previous.moved : Boolean((page.fromAt !== undefined && !unlinked) || page.cursor || page.includeLine)
          // Scroll to the target for a new page, or a focus's read-on that
          // found it; a user's Load more keeps the list where it is.
          const scroll = !page.append || (page.autoPages !== undefined && target !== previous.target)
          const focusMissed = focusAt === undefined || reached || readOn ? undefined : data.next_cursor ? 'after' as const : 'none' as const
          return { status: readOn ? 'loading' : 'ready', data, rows, target, moved, focusMissed, scrollNonce: (previous.scrollNonce ?? 0) + (scroll ? 1 : 0) }
        })
        if (readOn) readRef.current?.({ cursor: data.next_cursor, append: true, focusAt, includeLine: page.includeLine, crashLines: page.crashLines, autoPages: (page.autoPages ?? 0) + 1 })
      })
      .catch(caught => {
        if (!reading.signal.aborted) setState(previous => ({ ...previous, status: 'error', error: readError(caught) }))
      })
  }, [currentName, filters, sessionKey, testId])
  readRef.current = read

  // Opening, a change of log or filters (each resets the page request), or
  // a focus reads its page. A focus not applied yet goes first, so opening
  // with one reads only its page.
  const pendingFocus = Boolean(focus && focus.nonce !== appliedFocus.current)
  const skippedRead = useRef(false)
  const readFor = useRef<{ request: PageRequest; read: typeof read } | null>(null)
  useEffect(() => {
    if (!open || !readable) {
      readFor.current = null
      return
    }
    if (pendingFocus) {
      // Only a viewer that has read nothing yet waits for the focus to read.
      skippedRead.current = !lastRequest.current.read
      return
    }
    skippedRead.current = false
    if (readFor.current?.request === request && readFor.current.read === read) return
    readFor.current = { request, read }
    read(request)
  }, [open, readable, read, request, pendingFocus])

  // A step selected on the lane or timeline: once the viewer is open and
  // readable (a focus that came earlier waits), show the step's session's
  // log from just before the step (with a clock offset) and mark its crash
  // excerpt's lines (by their text, with or without one).
  useEffect(() => {
    if (!focus || focus.nonce === appliedFocus.current || !open || !readable) return
    appliedFocus.current = focus.nonce
    const name = deviceLogForFocus(logs, current?.name, focus.recording, focus.atMs) ?? current?.name
    const log = logs.find(item => item.name === name) ?? current
    setLogName(log?.name)
    if (log?.name !== current?.name) setCrashChoice('')
    setHighlight(log?.name === current?.name ? crashExcerptRows(rowsRef.current, focus.crashLines) : new Set())
    const placed = deviceLogOffsetMs(log?.log) !== undefined && !(log && unplaced.current.has(log.name))
    if (typeof focus.atMs === 'number' && placed) {
      setRequest({ fromAt: focus.atMs - FOCUS_LEAD_MS, focusAt: focus.atMs, crashLines: focus.crashLines })
      return
    }
    // No clock: a crashed step's crash line is found by its text.
    setCrashSeek(focus.crashLines?.length ? focus.crashLines : undefined)
    if (log?.name !== current?.name || skippedRead.current) setRequest({})
  }, [focus, open, readable, logs, current])

  useEffect(() => {
    const data = state.data
    if (!crashSeek || state.status !== 'ready' || !data || data.log.name !== currentName) return
    setCrashSeek(undefined)
    const crash = crashLineForExcerpt(data.crashes, crashSeek)
    if (!crash) return
    if (state.rows.some(row => row.line === crash.line)) setState(previous => ({ ...previous, target: crash.line, scrollNonce: (previous.scrollNonce ?? 0) + 1 }))
    else setRequest(crashJump(crash.line))
  }, [crashSeek, state.status, state.data, state.rows, currentName])

  // The rows loaded are checked against the focus's crash lines.
  const crashLines = focus?.crashLines
  useEffect(() => {
    if (crashLines?.length) setHighlight(crashExcerptRows(state.rows, crashLines))
  }, [state.rows, crashLines])

  const rows = state.rows
  rowsRef.current = rows
  const virtualize = rows.length > VIRTUALIZE_ROWS
  const virtualizer = useVirtualizer({
    count: virtualize ? rows.length : 0,
    getScrollElement: () => (virtualize ? listRef.current : null),
    estimateSize: () => ROW_HEIGHT,
    // The header row is above the rows.
    scrollMargin: ROW_HEIGHT,
    overscan: 20,
  })

  // Scroll the target line into view once it is loaded, just below the
  // sticky header row (within the list: the page itself does not move);
  // once per scrollNonce, so a Load more that keeps the mark leaves the
  // list where the reader is.
  const scrolledNonce = useRef<number | undefined>(undefined)
  useEffect(() => {
    if (state.target === undefined || state.scrollNonce === scrolledNonce.current) return
    const index = rows.findIndex(row => row.line === state.target)
    const list = listRef.current
    if (index < 0 || !list) return
    if (virtualize) {
      // A virtual row's start counts the header as the scroll margin.
      const start = virtualizer.measurementsCache[index]?.start
      if (start === undefined) return
      list.scrollTop = rowScrollTop(start, ROW_HEIGHT)
    } else {
      const element = list.querySelector<HTMLElement>(`[data-line="${state.target}"]`)
      if (!element) return
      list.scrollTop = rowScrollTop(element.offsetTop, headerRef.current?.offsetHeight || ROW_HEIGHT)
    }
    scrolledNonce.current = state.scrollNonce
  }, [state.target, state.scrollNonce, rows, virtualize, virtualizer])

  const info = (state.data?.log.name === currentName ? state.data?.log.info : undefined) ?? current?.log
  const zone = useMemo(() => viewerTimeZone(), [])
  const startOver = () => setRequest({})
  // A filter change keeps the page's place (a step's window, a crash jump).
  const changeFilters = (next: (previous: DeviceLogFilters) => DeviceLogFilters) => {
    setFilters(next)
    setRequest(samePlace(request))
  }
  const applyQuery = () => {
    if (draftQuery !== filters.query) changeFilters(previous => ({ ...previous, query: draftQuery }))
  }
  // The log's last page (any status): its crash list belongs to the log.
  const logData = state.data?.log.name === currentName ? state.data : undefined
  // A page that is in and current: its notes, footer and cursor.
  const pageData = state.status === 'ready' ? logData : undefined
  const jumpToCrash = () => {
    const line = Number(crashChoice)
    const crash = logData?.crashes.find(item => item.line === line)
    if (!crash) return
    // The crash line passes the filters, with some lines before it, and
    // selects its step (the log stays at the crash).
    setRequest(crashJump(line))
    const at = crash.at ? Date.parse(crash.at) : NaN
    onSelectTime?.(Number.isFinite(at) ? at : undefined, crash.text)
  }
  const toggleExpanded = (line: number) => setExpanded(previous => {
    const next = new Set(previous)
    if (next.has(line)) next.delete(line)
    else next.add(line)
    return next
  })

  const rowView = (row: DeviceLogRow, index?: number) => {
    const time = deviceLogRowTime(row, info, origin, clock)
    const level = row.level as DeviceLogLevel | undefined
    const long = row.text.length > LONG_LINE_CHARS
    const wide = expanded.has(row.line)
    const classes = ['device-log-row']
    if (row.marker) classes.push('device-log-marker')
    if (row.crash) classes.push('device-log-crash')
    if (level) classes.push(`device-log-level-${level}`)
    if (wide) classes.push('device-log-expanded')
    if (row.line === state.target || highlight.has(row.line)) classes.push('device-log-target')
    return (
      <div
        key={row.line}
        className={classes.join(' ')}
        data-line={row.line}
        data-index={index}
        ref={index !== undefined ? virtualizer.measureElement : undefined}
        role="row"
        aria-rowindex={row.line + 1}
      >
        <span className="device-log-line" role="cell">{row.line.toLocaleString()}</span>
        <span className="device-log-time" role="cell" title={row.device_time ? `Device time ${row.device_time}` : undefined}>
          {time.atMs !== undefined && onSelectTime ? <button type="button" className="device-log-time-link" onClick={() => onSelectTime(time.atMs!)} title="Select the step at this time">{time.text}</button> : time.text}
        </span>
        <span className="device-log-level" role="cell" title={level ? DEVICE_LOG_LEVEL_NAMES[level] : undefined}>{level ?? ''}</span>
        <span className="device-log-text" role="cell" title={long && !wide ? row.text.slice(0, MAX_TITLE_CHARS) : undefined}>
          {row.crash && <span className="sr-only">Crash line: </span>}
          {row.marker && <span className="sr-only">Lines left out: </span>}
          {long && (
            <button type="button" className="device-log-expand" aria-expanded={wide} aria-label={wide ? 'Show this line on one row' : 'Show the whole line'} onClick={() => toggleExpanded(row.line)}>
              {wide ? '▾' : '▸'}
            </button>
          )}
          {row.text}
        </span>
      </div>
    )
  }

  const unavailable = logs.length === 0
    ? `This session's device log was not kept: ${omittedText || 'no reason was recorded'}.`
    : expired
      ? 'This device log is past its retention.'
      : !canRead
        ? 'The device log needs editor access; editors can read it here.'
        : evidenceLoading
          ? 'Loading the device evidence list…'
          : evidenceUnavailable
            ? 'The device evidence list could not be loaded, so the device log cannot be shown.'
            : ''
  // A page's notes, counts and cursor show only once it is in.
  const data = pageData
  const noRows = state.status === 'ready' && rows.length === 0
  const summary = logs.length === 0 ? 'not kept' : logs.length === 1 ? deviceLogSize(logs[0].bytes) : `${logs.length.toLocaleString()} logs`

  return (
    <section className="device-log-viewer" aria-label={`Device log · ${laneLabel}`} data-testid="device-log-viewer">
      <button type="button" className="device-log-toggle" aria-expanded={open} onClick={() => setOpen(value => !value)}>
        {open ? '▾' : '▸'} Device log · {laneLabel}
        <span className="run-report-muted"> ({summary}{logs.length > 0 && omitted > 0 ? `, ${omitted.toLocaleString()} not kept` : ''})</span>
      </button>
      {open && (unavailable ? <p className="run-report-muted device-log-note" role="note">{unavailable}</p> : (
        <div className="device-log-body">
          <div className="device-log-toolbar">
            {logs.length > 1 && (
              <label>
                Session log
                <select value={current?.name ?? ''} onChange={event => { setLogName(event.target.value); setHighlight(new Set()); setCrashChoice(''); startOver() }}>
                  {logs.map((log, index) => (
                    <option key={log.name} value={log.name}>
                      {`${index + 1}: from ${reportTime(log.started_at, 'axis', { origin, clock })} (${deviceLogSize(log.bytes)})`}
                    </option>
                  ))}
                </select>
              </label>
            )}
            <label>
              Level
              <select value={filters.level} onChange={event => { const level = event.target.value; changeFilters(previous => ({ ...previous, level })) }}>
                {DEVICE_LOG_LEVEL_FILTERS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
              </select>
            </label>
            <label>
              Text
              <input
                type="search"
                autoComplete="off"
                value={draftQuery}
                maxLength={MAX_DEVICE_LOG_QUERY_BYTES}
                placeholder="Find in the log"
                onChange={event => setDraftQuery(event.target.value)}
                onKeyDown={event => { if (event.key === 'Enter') applyQuery() }}
                onBlur={applyQuery}
              />
            </label>
            <label className="checkbox-label">
              <input type="checkbox" checked={filters.appOnly} onChange={event => { const appOnly = event.target.checked; changeFilters(previous => ({ ...previous, appOnly })) }} />
              App only
            </label>
            {logData && logData.crashes.length > 0 && (
              <>
                <label>
                  Crashes
                  <select value={crashChoice} onChange={event => setCrashChoice(event.target.value)}>
                    <option value="">Choose a crash…</option>
                    {logData.crashes.map(crash => (
                      <option key={crash.line} value={crash.line}>
                        {`Line ${crash.line.toLocaleString()}: ${crashLabel(crash.kind)}${crash.process ? ` in ${crash.process}` : ''}${crash.at ? ` at ${reportTime(crash.at, 'axis', { origin, clock })}` : ''}`}
                      </option>
                    ))}
                  </select>
                </label>
                <button type="button" className="btn btn-sm btn-secondary" disabled={!crashChoice} onClick={jumpToCrash}>Go to the crash</button>
              </>
            )}
            {state.moved && (
              <button type="button" className="btn btn-sm btn-ghost" onClick={startOver}>From the start</button>
            )}
            {current && <DeviceLogDownload testId={testId} name={current.name} />}
          </div>
          <p className="run-report-muted device-log-note">
            {deviceLogClockNote(info, logData?.linkable)}{' '}
            {clock ? `Times are shown in ${zone}, your time zone.` : 'Times are elapsed from the run’s start.'}
            {info?.omitted_lines ? ` The log reached its size limit: ${info.omitted_lines.toLocaleString()} lines from its middle were not kept (marked where).` : ''}
            {omitted > 0 && omittedText ? ` ${omitted.toLocaleString()} of this lane's device logs were not kept: ${omittedText}.` : ''}
            {data?.crashes_truncated ? ' Only the first crashes are listed.' : ''}
          </p>
          {(data?.notes ?? []).map(note => <p key={note} className="run-report-muted device-log-note" role="note">{note}</p>)}
          {state.status === 'ready' && state.focusMissed && (
            <p className="run-report-muted device-log-note" role="note">
              {state.focusMissed === 'after' ? 'The step starts after the lines shown; Load more reads on.' : 'No line at or after the step’s start matches.'}
            </p>
          )}
          {state.status === 'error' && (
            <p className="device-log-note" role="alert">
              {state.error}{' '}
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => read(lastRequest.current)}>Retry</button>
            </p>
          )}
          <div className="device-log-rows" ref={listRef} role="table" aria-label="Device log lines" aria-rowcount={data ? data.total_lines + 1 : undefined}>
            <div className="device-log-row device-log-header" role="row" aria-rowindex={1} ref={headerRef}>
              <span role="columnheader">Line</span>
              <span role="columnheader">Time</span>
              <span role="columnheader" title="Level">Lv</span>
              <span role="columnheader">Text</span>
            </div>
            {virtualize ? (
              <div role="rowgroup" style={{ height: virtualizer.getTotalSize(), position: 'relative' }}>
                {virtualizer.getVirtualItems().map(item => (
                  <div key={item.key} role="presentation" style={{ position: 'absolute', top: 0, left: 0, right: 0, transform: `translateY(${item.start - ROW_HEIGHT}px)` }}>
                    {rowView(rows[item.index], item.index)}
                  </div>
                ))}
              </div>
            ) : <div role="rowgroup">{rows.map(row => rowView(row))}</div>}
          </div>
          {noRows && (
            <p className="run-report-muted device-log-note">
              {data?.partial || data?.next_cursor
                ? `No match in the ${data.scanned_lines.toLocaleString()} lines read so far; Load more keeps searching.`
                : 'No line matches.'}
            </p>
          )}
          <div className="device-log-footer">
            {state.status === 'loading' && <span className="run-report-muted">Loading the device log…</span>}
            {data && <span className="run-report-muted">{`${rows.length.toLocaleString()} lines shown of ${data.total_lines.toLocaleString()}`}{data.partial ? '; only part of the log was read, so this page is not full' : ''}</span>}
            {pageData?.next_cursor && (
              <button type="button" className="btn btn-sm btn-secondary" onClick={() => read({ cursor: pageData.next_cursor, append: true, includeLine: lastRequest.current.includeLine })}>Load more</button>
            )}
          </div>
        </div>
      ))}
    </section>
  )
}
