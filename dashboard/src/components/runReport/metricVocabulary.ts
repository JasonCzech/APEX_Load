/**
 * The Run Results vocabulary: one label, unit and rounding rule per metric, and
 * the one rule for how a run's times are shown. The id set is closed, and the
 * file imports nothing, so any card can read it at no cost to its route.
 *
 * Only the quantities every protocol shares are here. Messaging, LLM and
 * browser cards keep their own domain terms.
 */

/** [label, unit]. Throughput and VUsers carry their qualifiers as ids of their own. */
const METRICS = {
  throughput: ['Throughput', '/s'],
  throughputPeak: ['Peak throughput', '/s'],
  throughputAverage: ['Run average throughput', '/s'],
  throughputTarget: ['Throughput target', '/s'],
  avgResponseTime: ['Avg response time', 'ms'],
  p50: ['P50 response time', 'ms'],
  p90: ['P90 response time', 'ms'],
  p95: ['P95 response time', 'ms'],
  p99: ['P99 response time', 'ms'],
  count: ['Count', ''],
  errorRate: ['Error rate', '%'],
  vusers: ['VUsers', ''],
  vusersPeak: ['Peak VUsers', ''],
  vusersConfigured: ['Configured VUsers', ''],
} as const satisfies Record<string, readonly [label: string, unit: '' | '/s' | 'ms' | '%']>

export type MetricId = keyof typeof METRICS
export const METRIC_IDS = Object.keys(METRICS) as MetricId[]

/**
 * Where a label is shown: a KPI tile or series name ("P95 response time"), a
 * table column ("P95 (ms)"), a chart axis ("P95 response time (ms)") or the
 * middle of a sentence ("peak throughput").
 */
export type MetricLabelForm = 'tile' | 'column' | 'axis' | 'sentence'

/** The table that holds per-transaction SLA results, on the page and in the export. */
export const SLA_SCOREBOARD_LABEL = 'SLA scoreboard'

/** The placeholder for a metric with no value (reportPresentation's MISSING_VALUE). */
const MISSING = '—'

export function metricUnit(id: MetricId): string {
  return METRICS[id][1]
}

export function metricLabel(id: MetricId, form: MetricLabelForm): string {
  const [label, unit] = METRICS[id]
  if (form === 'tile') return label
  // Percentile and VUser labels open with a term that keeps its capital.
  if (form === 'sentence') return /^(P\d|VUsers)/.test(label) ? label : label[0].toLowerCase() + label.slice(1)
  // A percentile column is named by its percentile alone: "P95 (ms)".
  const name = form === 'column' ? label.replace(/^(P\d+) response time$/, '$1') : label
  return unit ? `${name} (${unit})` : name
}

/**
 * A metric's value by its rounding rule: throughput to one decimal from 1/s
 * and two below it, response times to whole milliseconds from 100 ms and one
 * decimal below, error rate to two decimals, counts and VUsers as grouped
 * integers. A throughput or error rate that is not zero never reads as zero:
 * below its last digit it is "<0.01". The unit follows the number unless a
 * column header already names it (withUnit false).
 */
export function formatMetric(id: MetricId, value: number | null | undefined, withUnit = true): string {
  if (typeof value !== 'number' || !Number.isFinite(value)) return MISSING
  const unit = METRICS[id][1]
  const digits = unit === '/s' ? (Math.abs(value) >= 1 ? 1 : 2) : unit === 'ms' ? (value >= 100 ? 0 : 1) : unit === '%' ? 2 : 0
  const fixed = (amount: number) => amount.toLocaleString(undefined, { minimumFractionDigits: digits, maximumFractionDigits: digits })
  // A rate too small for its last digit is not zero.
  const text = (unit === '%' || unit === '/s') && value > 0 && value < 0.01 ? `<${fixed(0.01)}` : fixed(value)
  if (!withUnit || !unit) return text
  return unit === '%' ? `${text}%` : `${text} ${unit}`
}

/**
 * How a run time is shown: on a chart axis, in a table or fact cell, or in a
 * chart's hover label.
 */
export type ReportTimeForm = 'axis' | 'cell' | 'hover'

export interface ReportTimeOptions {
  /** Run start (or the first sample when it is unknown), in epoch milliseconds: the zero of elapsed time. */
  origin?: number
  /** 'axis' only: clock time in the viewer's zone instead of elapsed time. */
  clock?: boolean
  /** 'axis' clock time only: the tick before this one, so the first tick after midnight carries its date. */
  previous?: number
  /** The viewer's zone when it is not the browser's (tests). Never the zone of the controller that recorded the run. */
  timeZone?: string
  /** Shown for a missing or unreadable time. */
  fallback?: string
}

function epochMs(value: string | number | Date | null | undefined): number {
  if (value === undefined || value === null || value === '') return Number.NaN
  return value instanceof Date ? value.getTime() : typeof value === 'number' ? value : Date.parse(value)
}

/** Elapsed run time: "2:05", "1:02:05"; a sample before the run start reads "-0:03". */
export function formatElapsed(milliseconds: number): string {
  const total = Math.round(Math.abs(milliseconds) / 1000)
  const hours = Math.floor(total / 3600)
  const minutes = Math.floor((total % 3600) / 60)
  const seconds = String(total % 60).padStart(2, '0')
  const text = hours > 0 ? `${hours}:${String(minutes).padStart(2, '0')}:${seconds}` : `${minutes}:${seconds}`
  return milliseconds < 0 && total > 0 ? `-${text}` : text
}

/**
 * The one time rule for the Run Results page.
 *
 * - 'cell': the viewer's local date and time, without the zone. A card names
 *   the zone once in its header (reportTimeZone), not beside every value.
 * - 'axis': elapsed time from the run start; with `clock`, the viewer's local
 *   time of day, and the date on the first tick after midnight.
 * - 'hover': elapsed time and the ISO-8601 UTC instant, as chart CSV carries them.
 *
 * Times recorded by another controller (an imported run) are shown in the
 * viewer's zone like any other.
 */
export function reportTime(value: string | number | Date | null | undefined, form: ReportTimeForm, options: ReportTimeOptions = {}): string {
  const { origin, clock = false, previous, timeZone, fallback = MISSING } = options
  const time = epochMs(value)
  if (!Number.isFinite(time)) return fallback
  const date = new Date(time)
  const elapsed = typeof origin === 'number' && Number.isFinite(origin) ? formatElapsed(time - origin) : undefined
  if (form === 'hover') return elapsed === undefined ? date.toISOString() : `${elapsed} elapsed · ${date.toISOString()}`
  if (form === 'cell') {
    return date.toLocaleString(undefined, { year: 'numeric', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit', second: '2-digit', timeZone })
  }
  if (!clock && elapsed !== undefined) return elapsed
  const timeOfDay = date.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit', second: '2-digit', timeZone })
  const day = (at: number) => new Date(at).toLocaleDateString(undefined, { month: 'short', day: 'numeric', timeZone })
  return typeof previous === 'number' && Number.isFinite(previous) && day(previous) !== day(time) ? `${day(time)}, ${timeOfDay}` : timeOfDay
}

/**
 * The viewer's zone abbreviation at a moment ("CDT"), for a card header. The
 * abbreviation depends on the moment because of daylight saving time; with no
 * moment it is the zone as of now.
 */
export function reportTimeZone(value?: string | number | Date | null, timeZone?: string): string {
  const time = epochMs(value)
  const parts = new Intl.DateTimeFormat(undefined, { timeZoneName: 'short', timeZone }).formatToParts(Number.isFinite(time) ? new Date(time) : new Date())
  return parts.find(part => part.type === 'timeZoneName')?.value ?? ''
}
