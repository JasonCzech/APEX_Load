import type { ProvisionalReading } from '../types/provisionalReading'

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
