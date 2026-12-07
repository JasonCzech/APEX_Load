import type { MetricsHistoryPoint } from '../../types'

// Keep original observations, including each bucket's extrema for every visible
// series. A time bucket is wider as the visible window grows. No averages or
// invented values are substituted for retained observations. The first sample
// of every run of explicit gaps (a null value: an interval that measured
// nothing, or a lost interval) is kept too, so a line breaks there instead of
// bridging it.
export function sampleTimeline(data: MetricsHistoryPoint[], keys: string[], width: number): MetricsHistoryPoint[] {
  const budget = Math.max(32, keys.length * 4 + 2, Math.min(2000, Math.floor(width * 2)))
  if (data.length <= budget || keys.length === 0) return data
  const buckets = Math.max(1, Math.floor((budget - 2 - 2 * keys.length) / (2 * keys.length)))
  const first = data[0].timestampMs
  const last = data[data.length - 1].timestampMs
  const timed = data.every(point => Number.isFinite(point.timestampMs)) && last! > first!
  const endpoints = new Map<string, [number, number]>()
  const groups = Array.from({ length: buckets }, () => new Map<string, [number, number]>())
  const gapStarts = new Set<number>()
  const inGap = new Set<string>()
  data.forEach((point, index) => {
    const fraction = timed && Number.isFinite(point.timestampMs) ? (point.timestampMs! - first!) / (last! - first!) : index / (data.length - 1)
    const group = groups[Math.max(0, Math.min(buckets - 1, Math.floor(fraction * buckets)))]
    for (const key of keys) {
      const value = point[key]
      if (value === null) {
        if (!inGap.has(key)) gapStarts.add(index)
        inGap.add(key)
        continue
      }
      if (typeof value !== 'number' || !Number.isFinite(value)) continue
      inGap.delete(key)
      const endpoint = endpoints.get(key)
      if (endpoint) endpoint[1] = index
      else endpoints.set(key, [index, index])
      const range = group.get(key)
      if (!range) group.set(key, [index, index])
      else {
        if (value < (data[range[0]][key] as number)) range[0] = index
        if (value >= (data[range[1]][key] as number)) range[1] = index
      }
    }
  })
  const selected = new Set([0, data.length - 1, ...gapStarts])
  for (const [first, last] of endpoints.values()) { selected.add(first); selected.add(last) }
  for (const group of groups) for (const [min, max] of group.values()) { selected.add(min); selected.add(max) }
  return [...selected].sort((a, b) => a - b).map(index => data[index])
}

/**
 * A moment in the viewer's zone as ISO-8601 with its offset:
 * "2026-10-05T07:00:10.000-05:00". Clock-time entry reads it back exactly,
 * to the millisecond and across midnight or a daylight-saving change.
 */
export function localTimestamp(timestamp: number): string {
  const date = new Date(timestamp)
  const pad = (value: number, width = 2) => String(value).padStart(width, '0')
  const offset = -date.getTimezoneOffset()
  const zone = `${offset < 0 ? '-' : '+'}${pad(Math.floor(Math.abs(offset) / 60))}:${pad(Math.abs(offset) % 60)}`
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}.${pad(date.getMilliseconds(), 3)}${zone}`
}

export interface ClockTimeOptions {
  /**
   * The run's range: the earliest moment a window may start and the last
   * sample. A bare clock time is the first time the clock reads it in here.
   */
  range?: readonly [number, number]
  /** The viewer's zone when it is not the browser's (tests). */
  timeZone?: string
}

const BARE_CLOCK_TIME = /^(\d{2}):(\d{2})(?::(\d{2}(?:\.\d{1,3})?))?$/

/** The date and time a zone's clocks show at an instant. */
function wallClock(time: number, timeZone?: string) {
  const parts = new Intl.DateTimeFormat('en-US', { timeZone, hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric', second: 'numeric' }).formatToParts(new Date(time))
  const part = (type: Intl.DateTimeFormatPartTypes) => Number(parts.find(item => item.type === type)?.value)
  return { year: part('year'), month: part('month'), day: part('day'), hour: part('hour'), minute: part('minute'), second: part('second') }
}

/** How far a zone's clocks are ahead of UTC at an instant, in milliseconds. */
function zoneOffset(time: number, timeZone?: string): number {
  const wall = wallClock(time, timeZone)
  return Date.UTC(wall.year, wall.month - 1, wall.day, wall.hour, wall.minute, wall.second) - Math.floor(time / 1000) * 1000
}

/**
 * The instants at which a zone's clocks read a time on a date: one; none when
 * the clocks skip it (daylight saving begins); two when they repeat it. `gap`
 * spans where a skipped time would have fallen, either side of the change.
 */
function instantsAt(year: number, month: number, day: number, hour: number, minute: number, timeZone?: string): { instants: number[]; gap: [number, number] } {
  const wall = Date.UTC(year, month - 1, day, hour, minute)
  // The offsets a day either side cover both sides of any change between them.
  const candidates = [wall - 86_400_000, wall + 86_400_000].map(probe => wall - zoneOffset(probe, timeZone))
  const instants = new Set(candidates.filter(instant => zoneOffset(instant, timeZone) === wall - instant))
  return { instants: [...instants].sort((left, right) => left - right), gap: [Math.min(...candidates), Math.max(...candidates)] }
}

/**
 * A bare clock time is the viewer's local time, the first time the clock reads
 * it inside the run's range: on the run's first date, or a later one for a
 * run that crosses midnight. A time the clocks skip is reported, not moved.
 */
function bareClockTime(clock: RegExpExecArray, origin: number, { range, timeZone }: ClockTimeOptions): number | 'nonexistent' | null {
  const hour = +clock[1]
  const minute = +clock[2]
  const seconds = +(clock[3] ?? 0)
  if (hour > 23 || minute > 59 || seconds >= 60) return null
  const [from, to] = range ?? [origin, origin]
  const first = wallClock(from, timeZone)
  let fallback: number | undefined
  let skipped = false
  for (let day = 0; day < 400; day++) {
    const date = new Date(Date.UTC(first.year, first.month - 1, first.day + day))
    // No zone is more than 14 hours ahead of UTC: later dates are past the run.
    if (day > 0 && Date.UTC(date.getUTCFullYear(), date.getUTCMonth(), date.getUTCDate(), hour, minute) - 14 * 3_600_000 > to) break
    const { instants, gap } = instantsAt(date.getUTCFullYear(), date.getUTCMonth() + 1, date.getUTCDate(), hour, minute, timeZone)
    // A skipped time is the reason only when the clocks change during the run.
    if (instants.length === 0 && gap[0] + seconds * 1000 <= to && gap[1] + seconds * 1000 >= from) skipped = true
    for (const instant of instants) {
      const time = instant + seconds * 1000
      if (time >= from && time <= to) return time
      fallback ??= time
    }
  }
  // Outside the range the time on the first date stands, for the range check to refuse.
  return skipped ? 'nonexistent' : fallback ?? null
}

/** A bare clock time that the viewer's clocks never show during the run: they moved forward past it. */
export function clockTimeDoesNotExist(value: string, origin: number, options: ClockTimeOptions = {}): boolean {
  const clock = BARE_CLOCK_TIME.exec(value.trim())
  return clock !== null && bareClockTime(clock, origin, options) === 'nonexistent'
}

export function parseTimelineTime(value: string, mode: 'relative' | 'clock', origin: number, options: ClockTimeOptions = {}): number | null {
  const text = value.trim()
  if (mode === 'clock') {
    // Clock-only input is the viewer's local time; ISO input specifies its
    // own date and zone.
    const clock = BARE_CLOCK_TIME.exec(text)
    if (clock) {
      const time = bareClockTime(clock, origin, options)
      return typeof time === 'number' ? time : null
    }
    if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(?::\d{2}(?:\.\d{1,3})?)?(Z|[+-]\d{2}:\d{2})$/.test(text)) return null
    const date = text.slice(0, 10)
    const day = new Date(`${date}T00:00:00Z`)
    if (!Number.isFinite(day.getTime()) || day.toISOString().slice(0, 10) !== date) return null
    const timestamp = Date.parse(text)
    return Number.isFinite(timestamp) ? timestamp : null
  }
  const duration = /^(\d+(?:\.\d+)?)(ms|s|m|h)?$/.exec(text)
  if (duration) {
    const units: Record<string, number> = { ms: 1, s: 1000, m: 60000, h: 3600000 }
    const result = origin + +duration[1] * units[duration[2] ?? 's']
    return Number.isFinite(result) ? result : null
  }
  const parts = /^(\d+):(\d{2})(?::(\d{2}(?:\.\d+)?))?$/.exec(text)
  if (!parts || +parts[2] >= 60 || +(parts[3] ?? 0) >= 60) return null
  const seconds = parts[3] === undefined ? +parts[1] * 60 + +parts[2] : +parts[1] * 3600 + +parts[2] * 60 + +parts[3]
  const result = origin + seconds * 1000
  return Number.isFinite(result) ? result : null
}

// Manual time entry needs a chronological clock for every row. Legacy history
// without timestamps can still use the categorical chart and index sliders.
export function timelineTimeBounds(data: readonly MetricsHistoryPoint[]): [number, number] | null {
  if (!data.length || data.some((point, index) => !Number.isFinite(point.timestampMs) || (index > 0 && point.timestampMs! < data[index - 1].timestampMs!))) return null
  return [data[0].timestampMs!, data[data.length - 1].timestampMs!]
}

export function timelineTimeWindow(data: readonly MetricsHistoryPoint[], start: number, end: number, runStart?: number): [number, number] | null {
  const bounds = timelineTimeBounds(data)
  if (!bounds) return null
  const [first, last] = bounds
  const minimum = Number.isFinite(runStart) ? Math.min(runStart!, first) : first
  if (!Number.isFinite(start) || !Number.isFinite(end) || start > end || start < minimum || end < first || end > last) return null
  // Include bracketing observations and every row sharing either boundary's
  // timestamp: summary and resource rows may carry distinct metrics at one time.
  let left = 0
  while (left + 1 < data.length && data[left + 1].timestampMs! <= start) left++
  while (left > 0 && data[left - 1].timestampMs === data[left].timestampMs) left--
  let right = left
  while (right < data.length - 1 && data[right].timestampMs! < end) right++
  while (right + 1 < data.length && data[right + 1].timestampMs === data[right].timestampMs) right++
  return [left, right]
}

/** A nearest sample further than this many of the lane's own sample intervals is not the hovered moment. */
const SYNC_MAX_INTERVALS = 2

// Different lanes retain different extrema; synchronize to the closest actual
// observation rather than requiring an exact match in their sampled arrays.
// A lane with no sample near the hovered time (it starts later, or has a gap
// there) shows no tooltip instead of snapping to an edge minutes away.
export function nearestTimelineTick(ticks: ReadonlyArray<{ value?: unknown }>, state: { activeLabel?: string | number }): number {
  const exact = ticks.findIndex(tick => String(tick.value) === String(state.activeLabel))
  if (exact >= 0) return exact
  const target = Number(state.activeLabel)
  if (!Number.isFinite(target)) return -1
  let best = -1
  let distance = Infinity
  const values: number[] = []
  ticks.forEach((tick, index) => {
    const value = Number(tick.value)
    if (Number.isFinite(value)) values.push(value)
    const delta = Math.abs(value - target)
    if (delta < distance) { best = index; distance = delta }
  })
  // The lane's sample interval: the median spacing of its own ticks.
  const gaps = values.slice(1).map((value, index) => Math.abs(value - values[index])).filter(gap => gap > 0).sort((a, b) => a - b)
  if (gaps.length > 0 && distance > SYNC_MAX_INTERVALS * gaps[Math.floor(gaps.length / 2)]) return -1
  return best
}
