/**
 * The Run Results vocabulary: one label, unit and rounding rule per metric, and
 * the one rule for how a run's times are shown. The id set is closed. The file
 * imports only the server's generated SLA status vocabulary (EX5.2), a small
 * constant, so any card can read it at little cost to its route.
 *
 * Only the quantities every protocol shares are here. Messaging, LLM and
 * browser cards keep their own domain terms.
 */
import { REPORT_SLA_STATUS_VOCABULARY } from '../../types/generated/reportBlockCatalog'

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

/**
 * One SLA status vocabulary for every SLA table on the page: the transaction
 * scoreboard, the metric SLAs, their filters and the rail. `warn` is a pass
 * within 10% of the limit (a metric SLA's warning-only limit that was missed
 * reads as such); `not_timed` had successes but none with a response time (an iPad
 * step whose screen was already there before its command); `not_observed` had
 * no samples to judge; `no_sla` had no rule.
 */
export type SlaStatusKind = 'pass' | 'warn' | 'fail' | 'not_timed' | 'not_observed' | 'no_sla'

/** Worst first: the scoreboard's default order. */
export const SLA_STATUS_KINDS: readonly SlaStatusKind[] = ['fail', 'warn', 'pass', 'not_timed', 'not_observed', 'no_sla']

export interface SlaStatusDetail {
  /** `warn`: the observed value as a percentage of the limit ("Pass — near limit (94%)"). */
  nearLimitPct?: number
  /** `fail`: only the error-rate limit failed. */
  errorRate?: boolean
  /** `warn` on a metric SLA whose limit is warning-only: the limit was missed. */
  warningOnly?: boolean
}

/** A stable SLA status key of the catalog's vocabulary ("fail_error_rate"). */
export type SlaStatusKey = (typeof REPORT_SLA_STATUS_VOCABULARY)[number]['status']

/**
 * A status's words from the server's one vocabulary (the generated catalog):
 * its detail with the observed percentage of the limit when it has one and
 * the percentage is known, else its label. An unknown status reads "No SLA".
 */
export function slaStatusText(status: string, nearLimitPct?: number): string {
  const entry = REPORT_SLA_STATUS_VOCABULARY.find(item => item.status === status)
    ?? REPORT_SLA_STATUS_VOCABULARY.find(item => item.status === 'no_sla')!
  if ('detail' in entry && typeof nearLimitPct === 'number' && Number.isFinite(nearLimitPct)) {
    return entry.detail.replace('{pct}', String(Math.round(nearLimitPct)))
  }
  return entry.label
}

/** The status key of a kind and its detail: an error-rate failure or a missed warning-only limit are their own. */
export function slaStatusKey(kind: SlaStatusKind, detail: SlaStatusDetail = {}): SlaStatusKey {
  if (kind === 'fail' && detail.errorRate) return 'fail_error_rate'
  if (kind === 'warn' && detail.warningOnly) return 'warn_warning_only'
  return kind
}

/** The one label of an SLA status; without detail it is the filter's word for the kind. */
export function slaStatusLabel(kind: SlaStatusKind, detail: SlaStatusDetail = {}): string {
  return slaStatusText(slaStatusKey(kind, detail), detail.nearLimitPct)
}

/**
 * A transaction SLA row's kind. Older archives say `na` for both an SLA with
 * no samples and no SLA at all; a row with no volume, or the "Not evaluated"
 * result, had nothing to judge.
 */
export function slaRowStatusKind(row: { result_kind?: string; result?: string; volume?: number }): SlaStatusKind {
  switch (row.result_kind) {
    case 'pass':
    case 'warn':
    case 'fail':
    case 'not_timed':
    case 'not_observed':
    case 'no_sla':
      return row.result_kind
    case 'na':
      return row.volume === 0 || row.result === 'Not evaluated' ? 'not_observed' : 'no_sla'
    default:
      return 'no_sla'
  }
}

/**
 * A transaction SLA row's one label: a near-limit pass carries its P95 as a
 * percentage of the limit, and a failure of the error-rate limit alone says so.
 */
export function slaRowStatusLabel(row: { result_kind?: string; result_status?: string; result?: string; volume?: number; p95_ms?: number; sla_ms?: number; has_sla?: boolean; limit_pct?: number | null }): string {
  const kind = slaRowStatusKind(row)
  const limit = row.has_sla ? row.sla_ms : undefined
  // The controller's percentage when it sent one; an older archive's from the row.
  const nearLimitPct = kind !== 'warn' ? undefined
    : typeof row.limit_pct === 'number' ? row.limit_pct
      : limit && limit > 0 && row.p95_ms && row.p95_ms > 0 ? row.p95_ms * 100 / limit : undefined
  return slaStatusText(slaRowStatusKey(row), nearLimitPct)
}

/**
 * A transaction SLA row's stable status key: the controller's
 * (`result_status`) when it is one of the row's kind, else the kind, with an
 * older archive's error-rate failure told by its label.
 */
export function slaRowStatusKey(row: { result_kind?: string; result_status?: string; result?: string; volume?: number }): SlaStatusKey {
  const kind = slaRowStatusKind(row)
  const known = REPORT_SLA_STATUS_VOCABULARY.find(item => item.status === row.result_status && item.kind === kind)
  if (known) return known.status
  return slaStatusKey(kind, { errorRate: kind === 'fail' && /error rate/i.test(row.result ?? '') })
}

/** A metric SLA result's kind (pkg/analysis statuses). */
export function metricSlaStatusKind(status: string | undefined): SlaStatusKind {
  switch (status) {
    case 'pass': return 'pass'
    case 'fail': return 'fail'
    case 'warning': return 'warn'
    case 'not_applicable': return 'no_sla'
    default: return 'not_observed'
  }
}

/**
 * What a timeline's throughput and error rate count, as the page's population
 * reads them: script transactions (automatic per-request rows left out),
 * requests, or every transaction row as recorded.
 */
export type TimelineCountBasis = 'script' | 'requests' | 'recorded'

const COUNT_BASIS_LABELS: Record<TimelineCountBasis, string> = {
  script: 'Script transactions',
  requests: 'Requests',
  recorded: 'All recorded rows',
}

/** "Script transactions", or in a sentence or after a series name, "script transactions". */
export function countBasisLabel(basis: TimelineCountBasis, form: 'tile' | 'sentence' = 'tile'): string {
  const label = COUNT_BASIS_LABELS[basis]
  return form === 'tile' ? label : label[0].toLowerCase() + label.slice(1)
}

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
