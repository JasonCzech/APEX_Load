import { describe, expect, it } from 'vitest'

import type { DeviceEvidenceSession, DeviceLogRow, DeviceStepRow } from '../../types'
import { placeSteps } from './deviceLaneModel'
import {
  boundedDeviceLogQuery,
  crashExcerptRows,
  crashLineForExcerpt,
  rowScrollTop,
  stepForLogTime,
  stepZoomWindow,
  deviceLogClockNote,
  deviceLogQueryString,
  deviceLogRowAtMs,
  deviceLogForFocus,
  deviceLogOmissionText,
  deviceLogRecording,
  deviceLogRowTime,
  deviceTimeOnGeneratorClock,
  firstRowAtOrAfter,
  formatDeviceLogTime,
  laneDeviceLogOmissions,
  laneDeviceLogOmitted,
  laneDeviceLogs,
  laneDeviceLogUnreadable,
  stepAtTime,
  MAX_DEVICE_LOG_QUERY_BYTES,
  NO_DEVICE_LOG_FILTERS,
} from './deviceLogModel'

const T0 = Date.UTC(2026, 11, 21, 10, 0, 0)

describe('the log route query', () => {
  it('names only what differs from the defaults', () => {
    expect(deviceLogQueryString(NO_DEVICE_LOG_FILTERS)).toBe('')
    expect(deviceLogQueryString({ level: 'error', query: '  FATAL  ', appOnly: true }, { log: 'device_log_x_00002.txt', fromAt: T0 + 1500.4, cursor: '41', limit: 5000, includeLine: 41 }))
      .toBe(`log=device_log_x_00002.txt&from_at=${T0 + 1500}&level=error&q=FATAL&app_only=true&cursor=41&include_line=41&limit=2000`)
    // A window that ends before it starts is closed at its start.
    expect(deviceLogQueryString(NO_DEVICE_LOG_FILTERS, { fromAt: 10, toAt: 5 })).toBe('from_at=10&to_at=10')
    // An instant before the epoch is not sent negative; a bad line is not sent.
    expect(deviceLogQueryString(NO_DEVICE_LOG_FILTERS, { fromAt: -5, includeLine: 0 })).toBe('from_at=0')
  })

  it('bounds the text to the server limit in whole characters', () => {
    const long = 'é'.repeat(200)
    const bounded = boundedDeviceLogQuery(long)
    expect(new TextEncoder().encode(bounded).length).toBeLessThanOrEqual(MAX_DEVICE_LOG_QUERY_BYTES)
    expect(bounded).toBe('é'.repeat(MAX_DEVICE_LOG_QUERY_BYTES / 2))
  })
})

describe('time mapping', () => {
  const info = { lines: 3, clock_offset_ms: 1500, clock_offset_error_ms: 20, device_utc_offset_minutes: 120 }

  it('maps a device time onto the generator clock with the offset', () => {
    const device = new Date(T0 + 1500).toISOString()
    expect(deviceTimeOnGeneratorClock(device, 1500)).toBe(T0)
    expect(deviceTimeOnGeneratorClock(device, undefined)).toBeUndefined()
    expect(deviceLogRowAtMs({ device_time: device }, info)).toBe(T0)
    // The server's at wins; without an offset nothing maps.
    expect(deviceLogRowAtMs({ at: new Date(T0 + 7).toISOString(), device_time: device }, info)).toBe(T0 + 7)
    expect(deviceLogRowAtMs({ device_time: device }, { lines: 1, clock_unavailable: 'no device time' })).toBeUndefined()
    expect(deviceLogRowAtMs({ device_time: device }, { lines: 1, clock_offset_ms: 5 })).toBeUndefined()
  })

  it('says how the clock maps, or why it does not', () => {
    expect(deviceLogClockNote(info)).toContain('1.5 s ahead of the load generator')
    expect(deviceLogClockNote(info)).toContain('± 20 ms')
    expect(deviceLogClockNote({ lines: 1, clock_offset_ms: -250, device_utc_offset_minutes: 0 })).toContain('0.25 s behind')
    expect(deviceLogClockNote({ lines: 1, clock_unavailable: 'the device time could not be read' })).toContain('No device clock offset was measured (the device time could not be read)')
    // An offset with no line placed (the server's linkable false).
    expect(deviceLogClockNote(info, false)).toContain('no line of this log could be placed')
    expect(deviceLogClockNote(info, true)).toContain('1.5 s ahead')
  })

  it('formats a line time to the millisecond', () => {
    expect(formatDeviceLogTime(T0 + 65_250, T0, false)).toBe('1:05.250')
    expect(formatDeviceLogTime(T0 - 400, T0, false)).toBe('-0:00.400')
    expect(formatDeviceLogTime(T0 + 3_725_001, T0, false)).toBe('1:02:05.001')
    expect(formatDeviceLogTime(T0 + 250, T0, true, 'UTC')).toMatch(/10:00:00\.250$/)
    // The hour after midnight is 00, never 24.
    expect(formatDeviceLogTime(Date.UTC(2026, 11, 22, 0, 5, 1, 120), undefined, true, 'UTC')).toBe('00:05:01.120')
  })

  it('links a time to its step and a step to its rows', () => {
    const at = (ms: number) => new Date(T0 + ms).toISOString()
    const steps = placeSteps([
      { event_id: 'a', name: 'Open', started_at: at(1000), duration_ms: 500, success: true },
      { event_id: 'b', name: 'Search', started_at: at(5000), duration_ms: 500, success: true },
    ] as DeviceStepRow[])
    expect(stepAtTime(steps, T0 + 500)).toBeUndefined()
    expect(stepAtTime(steps, T0 + 4000)?.row.event_id).toBe('a')
    expect(stepAtTime(steps, T0 + 9000)?.row.event_id).toBe('b')
    const rows: DeviceLogRow[] = [{ line: 1, text: 'raw' }, { line: 2, text: 'x', at: at(4000) }, { line: 3, text: 'y', at: at(6000) }]
    expect(firstRowAtOrAfter(rows, T0 + 5000)).toBe(2)
    expect(firstRowAtOrAfter(rows, T0 + 7000)).toBe(-1)
  })

  it('shows an unplaced line with its own device time', () => {
    expect(deviceLogRowTime({ line: 1, text: 'x', at: new Date(T0 + 1250).toISOString() }, info, T0, false)).toEqual({ atMs: T0 + 1250, text: '0:01.250' })
    expect(deviceLogRowTime({ line: 2, text: 'x', local_time: '12-20 10:26:01.123' }, { lines: 1 }, T0, false)).toEqual({ text: '12-20 10:26:01.123 (device)' })
    expect(deviceLogRowTime({ line: 3, text: 'raw' }, { lines: 1 }, T0, false)).toEqual({ text: '' })
  })

  it('picks a crash\'s step by its excerpt, and a time\'s step by the step\'s own start', () => {
    const at = (ms: number) => new Date(T0 + ms).toISOString()
    const crash = '12-21 10:00:08.000 1 1 E AndroidRuntime: FATAL EXCEPTION: main'
    const steps = placeSteps([
      // Drawn from its UI start (sent 2 s in); its preparation is still its own.
      { event_id: 'a', name: 'Open', started_at: at(1000), duration_ms: 3000, ui_ms: 500, sent_offset_ms: 2000, success: true },
      { event_id: 'b', name: 'Search', started_at: at(5000), duration_ms: 500, success: false, has_crash: true, crash: { kind: 'app_crash', lines: [crash] } },
    ] as DeviceStepRow[])
    expect(stepAtTime(steps, T0 + 1500)?.row.event_id).toBe('a')
    // The crash line's time is in the first step, but the second step's excerpt holds it (cut to 240 characters by the server).
    expect(stepForLogTime(steps, T0 + 1500, crash.slice(0, 30))?.row.event_id).toBe('b')
    expect(stepForLogTime(steps, T0 + 1500, 'another line')?.row.event_id).toBe('a')
    expect(stepForLogTime(steps, undefined, 'another line')).toBeUndefined()
    expect(crashLineForExcerpt([{ line: 9, text: 'other' }, { line: 40, text: crash }], [crash])?.line).toBe(40)
    expect(crashLineForExcerpt([{ line: 9, text: 'other' }], [crash])).toBeUndefined()
  })

  it('moves a zoom that does not reach a step to hold it, keeping its width', () => {
    const [step] = placeSteps([{ event_id: 'a', name: 'Open', started_at: new Date(T0 + 7000).toISOString(), duration_ms: 500, success: true }] as DeviceStepRow[])
    expect(stepZoomWindow(step, T0, 20_000, 30_000)).toEqual({ from: 2000, to: 12_000 })
    expect(stepZoomWindow(step, T0, 5000, 10_000)).toBeUndefined()
    expect(stepZoomWindow(step, T0, undefined, undefined)).toBeUndefined()
    // Never before the run's start.
    expect(stepZoomWindow(step, T0, 60_000, 80_000)).toEqual({ from: 0, to: 20_000 })
    // A given width (the zoom clamped to the run) instead of the window's.
    expect(stepZoomWindow(step, T0, 20_000, 30_000, 4000)).toEqual({ from: 5000, to: 9000 })
  })

  it('scrolls a target row to just below the sticky header', () => {
    expect(rowScrollTop(20 + 20 * 7, 20)).toBe(140)
    expect(rowScrollTop(20, 20)).toBe(0)
    expect(rowScrollTop(5, 20)).toBe(0)
  })

  it('finds a crash excerpt in the log by its lines, with no clock', () => {
    const rows: DeviceLogRow[] = [{ line: 7, text: '12-20 10:00:00.000 1 1 E AndroidRuntime: FATAL EXCEPTION: main' }, { line: 8, text: 'other' }]
    expect([...crashExcerptRows(rows, ['12-20 10:00:00.000 1 1 E AndroidRuntime: FATAL EXCEPTION: main  ', ''])]).toEqual([7])
    expect(crashExcerptRows(rows, undefined).size).toBe(0)
  })
})

describe('a lane\'s logs', () => {
  it('lists the kept logs in the order they started and counts those left out', () => {
    const recordings = [
      { recording: 'b'.repeat(32), artifacts: [{ name: 'device_log_b_00001.txt', kind: 'device_log', sequence: 1, bytes: 9, started_at: new Date(T0 + 60_000).toISOString() }, { name: 'v.mp4', kind: 'device_video', sequence: 1, bytes: 1 }], omitted: { device_log: { archive_quota: 2 } } },
      { recording: 'a'.repeat(32), artifacts: [{ name: 'device_log_a_00001.txt', kind: 'device_log', sequence: 1, bytes: 9, started_at: new Date(T0).toISOString() }] },
    ] as DeviceEvidenceSession[]
    expect(laneDeviceLogs(recordings).map(log => log.name)).toEqual(['device_log_a_00001.txt', 'device_log_b_00001.txt'])
    expect(laneDeviceLogOmitted(recordings)).toBe(2)
    expect(laneDeviceLogs([])).toEqual([])
  })

  it('says why logs were not kept', () => {
    const recordings = [
      { recording: 'a'.repeat(32), record: { crash_log_unavailable: 'iOS device logs are not read yet' }, omitted: { device_log: { log_unreadable: 1 } } },
      { recording: 'b'.repeat(32), omitted: { device_log: { handoff_failed: 2, archive_quota: 0 } } },
    ] as DeviceEvidenceSession[]
    expect(laneDeviceLogOmissions(recordings)).toEqual({ log_unreadable: 1, handoff_failed: 2 })
    expect(laneDeviceLogUnreadable(recordings)).toBe('iOS device logs are not read yet')
    expect(deviceLogOmissionText(laneDeviceLogOmissions(recordings), laneDeviceLogUnreadable(recordings)))
      .toBe('it could not be handed to the run archive; the device log could not be read: iOS device logs are not read yet')
    expect(deviceLogOmissionText({ new_reason: 1 })).toBe('left out (new_reason)')
    expect(deviceLogOmissionText({})).toBe('no reason was recorded')
  })

  it('picks the log a step belongs in, by its recording and its time', () => {
    const a = 'a'.repeat(32)
    const b = 'b'.repeat(32)
    const logs = [
      { name: `device_log_${a}_00001.txt`, kind: 'device_log', sequence: 1, bytes: 1, started_at: new Date(T0).toISOString() },
      { name: `device_log_${a}_00002.txt`, kind: 'device_log', sequence: 2, bytes: 1, started_at: new Date(T0 + 60_000).toISOString() },
      { name: `device_log_${b}_00001.txt`, kind: 'device_log', sequence: 1, bytes: 1, started_at: new Date(T0 + 120_000).toISOString() },
    ]
    expect(deviceLogRecording(logs[1].name)).toBe(a)
    expect(deviceLogRecording('device_video_x_00001.mp4')).toBeUndefined()
    // A step of recording a after its log was taken in parts: the second part.
    expect(deviceLogForFocus(logs, logs[2].name, a, T0 + 90_000)).toBe(logs[1].name)
    expect(deviceLogForFocus(logs, logs[2].name, a, T0 + 30_000)).toBe(logs[0].name)
    // A step of a recording with no log: by time.
    expect(deviceLogForFocus(logs, logs[0].name, 'c'.repeat(32), T0 + 130_000)).toBe(logs[2].name)
    // Neither: the current log.
    expect(deviceLogForFocus(logs, logs[1].name, undefined, undefined)).toBe(logs[1].name)
  })
})
