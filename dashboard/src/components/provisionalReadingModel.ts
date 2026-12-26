import type { ProvisionalReading } from '../types/provisionalReading'
import { formatTimeOfDay } from '../utils/dateTime'

const PROVISIONAL_READING_SCHEMA = 'apexload.root_cause_provisional.v1'
const PROVISIONAL_READING_MESSAGE = 'rca_provisional'
/** The controller holds this many of a run. */
const MAX_PROVISIONAL_READINGS = 5
const STATES = new Set(['reading', 'nothing_found', 'skipped'])

const time = (value: unknown) => typeof value === 'string' ? Date.parse(value) : Number.NaN

/** A reading of the run as the page shows it, or undefined for anything else. */
export function parseProvisionalReading(value: unknown, testId: string): ProvisionalReading | undefined {
  if (!value || typeof value !== 'object') return undefined
  const reading = value as Partial<ProvisionalReading>
  if (reading.schema_version !== PROVISIONAL_READING_SCHEMA || reading.test_id !== testId) return undefined
  if (typeof reading.generation !== 'number' || typeof reading.sequence !== 'number' || !STATES.has(reading.state ?? '')) return undefined
  if (typeof reading.level?.label !== 'string' || [reading.level.start, reading.level.end, reading.computed_at].some(at => Number.isNaN(time(at)))) return undefined
  return {
    ...reading,
    validity: reading.validity ? { ...reading.validity, reasons: reading.validity.reasons ?? [] } : undefined,
    changes: reading.changes ?? [],
    // A reading of a run in progress supports low confidence at most.
    possible_explanations: (reading.possible_explanations ?? [])
      .filter(explanation => explanation.confidence === 'low')
      .map(explanation => ({ ...explanation, reasons: explanation.reasons ?? [], evidence: explanation.evidence ?? [] })),
    missing_evidence: reading.missing_evidence ?? [],
  } as ProvisionalReading
}

/** The provisional reading a WebSocket message carries, if it is one of this run. */
export function provisionalReadingFromMessage(message: { type: string; data?: unknown }, testId: string): ProvisionalReading | undefined {
  return message.type === PROVISIONAL_READING_MESSAGE ? parseProvisionalReading(message.data, testId) : undefined
}

export const provisionalReadingKey = (reading: ProvisionalReading) => `${reading.generation}:${reading.sequence}:${reading.computed_at}`

/**
 * Readings with one more, newest level first. A later execution's reading
 * replaces those of an earlier one. Levels are ordered by when they ended, not
 * by sequence, which starts again when another controller takes over the run.
 */
export function withProvisionalReading(readings: readonly ProvisionalReading[], next: ProvisionalReading): ProvisionalReading[] {
  if (readings.some(reading => reading.generation > next.generation)) return [...readings]
  return [next, ...readings.filter(reading => reading.generation === next.generation && provisionalReadingKey(reading) !== provisionalReadingKey(next))]
    .sort((a, b) => time(b.level.end) - time(a.level.end) || time(b.computed_at) - time(a.computed_at))
    .slice(0, MAX_PROVISIONAL_READINGS)
}

export const provisionalLevelText = ({ level }: ProvisionalReading) => `${level.label || 'Load level'}, ${formatTimeOfDay(level.start)} to ${formatTimeOfDay(level.end)}`

export function provisionalSummaryText(reading: ProvisionalReading): string {
  if (reading.state === 'skipped') return 'not read'
  if (reading.changes.length === 0) return 'no change found'
  const changes = reading.changes.length + (reading.more_changes ?? 0)
  return `${changes} ${changes === 1 ? 'change' : 'changes'}`
}

/**
 * Why more than one change may have been first. Two that began further apart than
 * their start times are uncertain are left unordered for one reason only: the
 * earlier was measured on requests that may belong to what changed later.
 */
export function provisionalOrderText({ changes }: ProvisionalReading): string {
  const first = changes.filter(change => change.may_be_first)
  let close = false
  let apart = false
  first.forEach((a, index) => first.slice(index + 1).forEach(b => {
    // Each uncertainty was cut to whole milliseconds.
    const known = (a.onset_uncertainty_ms ?? 0) + (b.onset_uncertainty_ms ?? 0) + 2
    if (Math.abs(time(a.onset) - time(b.onset)) > known) apart = true
    else close = true
  }))
  const reasons = [
    ...(close ? [`${apart ? 'some start times' : 'their start times'} are too close for how exactly they are known`] : []),
    ...(apart ? ['some were measured on requests that may belong to a change that seems to have begun later, whose result only came once they had ended'] : []),
  ]
  return `Which of these moved first cannot be told${reasons.length > 0 ? `: ${reasons.join(', and ')}` : ''}.`
}

/** What a screen reader is told of the latest reading, on its own. */
export const provisionalAnnouncement = (latest: ProvisionalReading | undefined) =>
  latest ? `Provisional load level reading. ${provisionalLevelText(latest)}: ${provisionalSummaryText(latest)}` : ''

export const PROVISIONAL_WAITING: Record<'none_yet' | 'not_held_here', string> = {
  none_yet: 'No load level reading yet. One appears when a steady level of about 90 seconds or more ends. Readings from before a controller restart are not kept.',
  not_held_here: 'Load level readings appear here as levels end. Those from before this page was opened are not shown.',
}
