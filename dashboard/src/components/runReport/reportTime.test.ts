import { describe, expect, it } from 'vitest'

import { formatElapsed, reportTime, reportTimeZone } from './metricVocabulary'
import { MISSING_VALUE } from './reportPresentation'
import { clockTimeDoesNotExist, localTimestamp, parseTimelineTime } from './timelineSampling'

// Every zone-dependent case names its zone, so the suite reads the same on
// any machine. The viewer here is in Chicago.
const CHICAGO = 'America/Chicago'
const start = Date.parse('2026-10-08T23:00:00Z') // 6:00:00 PM CDT

// The viewer's locale decides separators and the 12- or 24-hour clock; only
// the parts the rule fixes are asserted: 6 PM in Chicago, whichever way it is written.
const sixPm = (rest: string) => new RegExp(`(^|\\D)(6|18)${rest}(\\D|$)`)

describe('reportTime', () => {
  it('shows a cell as the viewer\'s local date and time, without the zone', () => {
    const cell = reportTime(start + 12_345, 'cell', { timeZone: CHICAGO })
    expect(cell).toBe(new Date(start + 12_345).toLocaleString(undefined, { year: 'numeric', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit', second: '2-digit', timeZone: CHICAGO }))
    expect(cell).toMatch(sixPm(':00:12'))
    expect(cell).toContain('2026')
    expect(cell).not.toMatch(/CDT|CST|GMT|UTC/)
    // ISO text, a Date and epoch milliseconds are the same moment.
    expect(reportTime('2026-10-08T23:00:12.345Z', 'cell', { timeZone: CHICAGO })).toBe(cell)
    expect(reportTime(new Date(start + 12_345), 'cell', { timeZone: CHICAGO })).toBe(cell)
  })

  it('names the zone once, by its abbreviation at that moment', () => {
    expect(reportTimeZone(start, CHICAGO)).toBe(new Intl.DateTimeFormat(undefined, { timeZoneName: 'short', timeZone: CHICAGO }).formatToParts(new Date(start)).find(part => part.type === 'timeZoneName')?.value)
    expect(reportTimeZone(start, 'UTC')).toMatch(/UTC|GMT/)
    // Summer and winter differ where daylight saving applies.
    expect(reportTimeZone(Date.parse('2026-07-01T12:00:00Z'), CHICAGO)).not.toBe(reportTimeZone(Date.parse('2026-12-01T12:00:00Z'), CHICAGO))
    expect(reportTimeZone(undefined, CHICAGO)).toBeTruthy()
  })

  it('shows an axis as elapsed time from the run start by default', () => {
    expect(reportTime(start, 'axis', { origin: start })).toBe('0:00')
    expect(reportTime(start + 125_000, 'axis', { origin: start })).toBe('2:05')
    expect(reportTime(start + 3_725_000, 'axis', { origin: start })).toBe('1:02:05')
    expect(reportTime(start + 36_000_000, 'axis', { origin: start })).toBe('10:00:00')
    // A sample the generators reported before the controller's run start.
    expect(reportTime(start - 3_000, 'axis', { origin: start })).toBe('-0:03')
    expect(formatElapsed(-200)).toBe('0:00')
  })

  it('shows a clock axis as the viewer\'s time of day', () => {
    const tick = reportTime(start + 125_000, 'axis', { origin: start, clock: true, timeZone: CHICAGO })
    expect(tick).toBe(new Date(start + 125_000).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit', second: '2-digit', timeZone: CHICAGO }))
    expect(tick).toMatch(sixPm(':02:05'))
    // Without a run start there is nothing to count from: the axis is a clock.
    expect(reportTime(start + 125_000, 'axis', { timeZone: CHICAGO })).toBe(tick)
  })

  it('carries elapsed time and the ISO-8601 UTC instant on hover', () => {
    expect(reportTime(start + 125_250, 'hover', { origin: start })).toBe('2:05 elapsed · 2026-10-08T23:02:05.250Z')
    expect(reportTime(start + 125_250, 'hover')).toBe('2026-10-08T23:02:05.250Z')
  })

  it('puts the date on the first clock tick after midnight and leaves elapsed time alone', () => {
    const beforeMidnight = Date.parse('2026-10-09T04:59:30Z') // 11:59:30 PM CDT, Oct 8
    const afterMidnight = Date.parse('2026-10-09T05:00:30Z') // 12:00:30 AM CDT, Oct 9
    const later = Date.parse('2026-10-09T05:01:30Z')
    const clock = (time: number, previous?: number) => reportTime(time, 'axis', { origin: start, clock: true, previous, timeZone: CHICAGO })
    const day = new Date(afterMidnight).toLocaleDateString(undefined, { month: 'short', day: 'numeric', timeZone: CHICAGO })
    expect(clock(beforeMidnight, start)).toBe(clock(beforeMidnight))
    expect(clock(afterMidnight, beforeMidnight)).toBe(`${day}, ${clock(afterMidnight)}`)
    expect(day).toContain('9')
    // Only the first tick of the new day carries the date.
    expect(clock(later, afterMidnight)).toBe(clock(later))
    // The same instants are one calendar day in UTC: midnight is the viewer's.
    expect(reportTime(afterMidnight, 'axis', { clock: true, previous: beforeMidnight, timeZone: 'UTC' })).toBe(reportTime(afterMidnight, 'axis', { clock: true, timeZone: 'UTC' }))
    // Elapsed time does not know about midnight.
    expect(reportTime(afterMidnight, 'axis', { origin: start, previous: beforeMidnight })).toBe('6:00:30')
  })

  it('keeps elapsed time steady across a daylight-saving change', () => {
    // US clocks fall back on 2026-11-01 at 07:00 UTC: 1:30 AM happens twice in Chicago.
    const runStart = Date.parse('2026-11-01T06:00:00Z') // 1:00 AM CDT
    const firstHalfPast = Date.parse('2026-11-01T06:30:00Z') // 1:30 AM CDT
    const secondHalfPast = Date.parse('2026-11-01T07:30:00Z') // 1:30 AM CST
    const clock = (time: number) => reportTime(time, 'axis', { origin: runStart, clock: true, timeZone: CHICAGO })
    expect(clock(firstHalfPast)).toBe(clock(secondHalfPast))
    expect(reportTimeZone(firstHalfPast, CHICAGO)).not.toBe(reportTimeZone(secondHalfPast, CHICAGO))
    expect(reportTime(firstHalfPast, 'axis', { origin: runStart })).toBe('30:00')
    expect(reportTime(secondHalfPast, 'axis', { origin: runStart })).toBe('1:30:00')
    // Hover and CSV keep the two apart by their UTC instants.
    expect(reportTime(firstHalfPast, 'hover', { origin: runStart })).toBe('30:00 elapsed · 2026-11-01T06:30:00.000Z')
    expect(reportTime(secondHalfPast, 'hover', { origin: runStart })).toBe('1:30:00 elapsed · 2026-11-01T07:30:00.000Z')
  })

  it('shows an imported run\'s times in the viewer\'s zone, not the source controller\'s', () => {
    // The same instant as a controller in Kolkata and one in UTC wrote it.
    const fromKolkata = '2026-10-09T04:30:00+05:30'
    const fromUtc = '2026-10-08T23:00:00Z'
    expect(reportTime(fromKolkata, 'cell', { timeZone: CHICAGO })).toBe(reportTime(fromUtc, 'cell', { timeZone: CHICAGO }))
    expect(reportTime(fromKolkata, 'cell', { timeZone: CHICAGO })).toMatch(sixPm(':00:00'))
    expect(reportTime(fromKolkata, 'hover')).toBe('2026-10-08T23:00:00.000Z')
  })

  it('shows the placeholder for a missing or unreadable time', () => {
    for (const form of ['axis', 'cell', 'hover'] as const) {
      for (const value of [undefined, null, '', 'not a time', Number.NaN]) expect(reportTime(value, form)).toBe(MISSING_VALUE)
      expect(reportTime(undefined, form, { fallback: 'Not recorded' })).toBe('Not recorded')
    }
  })
})

describe('local clock entry', () => {
  it('writes a moment in the viewer\'s zone with its offset, and reads it back exactly', () => {
    for (const moment of [start, start + 250, Date.parse('2026-11-01T06:30:00.007Z'), Date.parse('2026-01-01T00:00:00Z')]) {
      const text = localTimestamp(moment)
      expect(text).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}[+-]\d{2}:\d{2}$/)
      expect(Date.parse(text)).toBe(moment)
      expect(parseTimelineTime(text, 'clock', start)).toBe(moment)
    }
  })

  it('reads a bare clock time as the viewer\'s local time on the run\'s local date', () => {
    const local = new Date(start)
    const pad = (value: number) => String(value).padStart(2, '0')
    const clock = `${pad(local.getHours())}:${pad(local.getMinutes())}:${pad(local.getSeconds())}`
    expect(parseTimelineTime(clock, 'clock', start)).toBe(start)
    expect(parseTimelineTime(`${clock}.5`, 'clock', start)).toBe(start + 500)
  })

  it('reads a bare time after midnight on the next date, for a run that crosses midnight', () => {
    // 11:50 PM on Oct 8 to 12:20 AM on Oct 9, in Chicago.
    const runStart = Date.parse('2026-10-09T04:50:00Z')
    const options = { range: [runStart, Date.parse('2026-10-09T05:20:00Z')] as const, timeZone: CHICAGO }
    expect(parseTimelineTime('23:55', 'clock', runStart, options)).toBe(Date.parse('2026-10-09T04:55:00Z'))
    expect(parseTimelineTime('00:10', 'clock', runStart, options)).toBe(Date.parse('2026-10-09T05:10:00Z'))
    expect(parseTimelineTime('00:10:30.5', 'clock', runStart, options)).toBe(Date.parse('2026-10-09T05:10:30.500Z'))
    expect(parseTimelineTime('00:20', 'clock', runStart, options)).toBe(Date.parse('2026-10-09T05:20:00Z'))
    // A time the run never reaches stays on the start date, for the range check to refuse.
    expect(parseTimelineTime('12:00', 'clock', runStart, options)).toBe(Date.parse('2026-10-08T17:00:00Z'))
    expect(parseTimelineTime('00:30', 'clock', runStart, options)).toBe(Date.parse('2026-10-08T05:30:00Z'))
    expect(clockTimeDoesNotExist('12:00', runStart, options)).toBe(false)
    // The same run does not cross midnight for a viewer in UTC.
    expect(parseTimelineTime('05:10', 'clock', runStart, { ...options, timeZone: 'UTC' })).toBe(Date.parse('2026-10-09T05:10:00Z'))
    // A run that starts before its first sample may open its window at the run start.
    const firstSample = runStart + 15 * 60_000
    expect(parseTimelineTime('23:50', 'clock', runStart, { range: [runStart, firstSample + 60_000], timeZone: CHICAGO })).toBe(runStart)
  })

  it('refuses a time the clocks skip, rather than moving it an hour', () => {
    // US clocks spring forward on 2026-03-08: 2:00 AM becomes 3:00 AM in Chicago (08:00Z).
    const runStart = Date.parse('2026-03-08T07:30:00Z') // 1:30 AM CST
    const options = { range: [runStart, Date.parse('2026-03-08T08:30:00Z')] as const, timeZone: CHICAGO } // to 3:30 AM CDT
    expect(parseTimelineTime('02:30', 'clock', runStart, options)).toBeNull()
    expect(clockTimeDoesNotExist('02:30', runStart, options)).toBe(true)
    expect(clockTimeDoesNotExist(' 02:00:15.5 ', runStart, options)).toBe(true)
    // The times either side of the gap are read as they are.
    expect(parseTimelineTime('01:45', 'clock', runStart, options)).toBe(Date.parse('2026-03-08T07:45:00Z'))
    expect(parseTimelineTime('03:15', 'clock', runStart, options)).toBe(Date.parse('2026-03-08T08:15:00Z'))
    expect(clockTimeDoesNotExist('01:45', runStart, options)).toBe(false)
    expect(clockTimeDoesNotExist('03:15', runStart, options)).toBe(false)
    // The same entry is an ordinary time where the clocks do not change, and on the day after.
    expect(clockTimeDoesNotExist('02:30', runStart, { ...options, timeZone: 'UTC' })).toBe(false)
    const nextDay = runStart + 86_400_000 - 3_600_000 // 1:30 AM CDT on Mar 9
    expect(parseTimelineTime('02:30', 'clock', nextDay, { range: [nextDay, nextDay + 7_200_000], timeZone: CHICAGO })).toBe(Date.parse('2026-03-09T07:30:00Z'))
    // A run that ends the evening before the change never reaches the gap:
    // 2:30 AM is simply outside it, on its own date.
    const eveningBefore = Date.parse('2026-03-08T02:00:00Z') // 8:00 PM CST on Mar 7
    const evening = { range: [eveningBefore, eveningBefore + 3_600_000] as const, timeZone: CHICAGO }
    expect(clockTimeDoesNotExist('02:30', eveningBefore, evening)).toBe(false)
    expect(parseTimelineTime('02:30', 'clock', eveningBefore, evening)).toBe(Date.parse('2026-03-07T08:30:00Z'))
    // So does one that starts after it.
    const afterTheChange = Date.parse('2026-03-08T09:00:00Z') // 4:00 AM CDT on Mar 8
    expect(clockTimeDoesNotExist('02:30', afterTheChange, { range: [afterTheChange, afterTheChange + 3_600_000], timeZone: CHICAGO })).toBe(false)
    // Only a bare clock time can be one the clocks skip.
    expect(clockTimeDoesNotExist('2026-03-08T02:30:00-06:00', runStart, options)).toBe(false)
    expect(clockTimeDoesNotExist('25:00', runStart, options)).toBe(false)
    expect(clockTimeDoesNotExist('not a time', runStart, options)).toBe(false)
  })

  it('reads a time the clocks repeat as its first occurrence inside the run', () => {
    // US clocks fall back on 2026-11-01: 1:30 AM happens at 06:30Z (CDT) and again at 07:30Z (CST).
    const first = Date.parse('2026-11-01T06:30:00Z')
    const second = Date.parse('2026-11-01T07:30:00Z')
    const whole = { range: [Date.parse('2026-11-01T06:00:00Z'), Date.parse('2026-11-01T08:00:00Z')] as const, timeZone: CHICAGO }
    expect(parseTimelineTime('01:30', 'clock', whole.range[0], whole)).toBe(first)
    const afterTheChange = { range: [Date.parse('2026-11-01T07:00:00Z'), Date.parse('2026-11-01T08:00:00Z')] as const, timeZone: CHICAGO }
    expect(parseTimelineTime('01:30', 'clock', afterTheChange.range[0], afterTheChange)).toBe(second)
  })
})
