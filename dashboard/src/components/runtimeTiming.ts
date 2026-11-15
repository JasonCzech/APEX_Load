export const SECONDS_INPUT_STEP = '0.001'

/** dsl.DefaultScriptConfig error_handling.retry_delay_ms: the delay an unset or 0 value runs with. */
export const ENGINE_RETRY_DELAY_MS = 1000

export interface RuntimePacingTiming {
  type?: string
  delay_ms?: number
  min_delay_ms?: number
  max_delay_ms?: number
  interval_ms?: number
  min_interval_ms?: number
  max_interval_ms?: number
  tps?: number
}

/**
 * Runtime timing is stored and transported as integer milliseconds, and
 * editors take milliseconds with a readable seconds hint. These seconds
 * readings serve that hint and the few fields stored in seconds.
 */
export function formatMillisecondsAsSecondsValue(
  valueMs: number | null | undefined,
  fallbackMs = 0,
  emptyWhenUndefined = false,
): string {
  if ((valueMs === undefined || valueMs === null) && emptyWhenUndefined) return ''
  const safeMs = valueMs ?? fallbackMs
  if (!Number.isFinite(safeMs)) return '0'
  const roundedSeconds = Math.round((safeMs / 1000) * 1000) / 1000
  return roundedSeconds.toFixed(3).replace(/\.?0+$/, '')
}

export function formatMillisecondsAsSecondsLabel(valueMs: number | null | undefined, fallbackMs = 0): string {
  return `${formatMillisecondsAsSecondsValue(valueMs, fallbackMs)}s`
}

export function parseSecondsInputAsMilliseconds(value: string, minSeconds = 0): number | null | undefined {
  if (value.trim() === '') return undefined
  const seconds = Number(value)
  if (!Number.isFinite(seconds)) return null
  const milliseconds = Math.round(Math.max(minSeconds, seconds) * 1000)
  // JSON stringifies Infinity/NaN as null, and integers above the safe range
  // silently lose millisecond precision. Keep an invalid draft local instead
  // of corrupting the persisted runtime setting through the change callback.
  if (!Number.isFinite(milliseconds) || !Number.isSafeInteger(milliseconds)) return null
  return milliseconds
}

/**
 * A typed millisecond value as a whole, non-negative (or at least min) number
 * of milliseconds; undefined for empty text and null for text that is not a
 * number, so an invalid draft stays local instead of reaching the setting.
 */
export function parseMillisecondsInput(value: string, min = 0): number | null | undefined {
  if (value.trim() === '') return undefined
  const parsed = Number(value)
  if (!Number.isFinite(parsed)) return null
  const milliseconds = Math.round(Math.max(min, parsed))
  return Number.isSafeInteger(milliseconds) ? milliseconds : null
}

/**
 * The readable form shown beside a millisecond value: "45 s", "1.5 s",
 * "0.25 s". Empty for zero, an unset value or a non-finite one, where a
 * seconds reading adds nothing.
 */
export function formatMillisecondsReadable(valueMs: number | null | undefined): string {
  if (valueMs === undefined || valueMs === null || !Number.isFinite(valueMs) || valueMs === 0) return ''
  return `${formatMillisecondsAsSecondsValue(valueMs)} s`
}

/**
 * A millisecond value as every runtime surface writes it: the stored
 * milliseconds with a readable hint, as in "45000 ms (45 s)". Values under a
 * second need no hint ("500 ms").
 */
export function formatMillisecondsWithHint(valueMs: number | null | undefined, fallbackMs = 0): string {
  const value = valueMs ?? fallbackMs
  if (!Number.isFinite(value)) return `${fallbackMs} ms`
  return Math.abs(value) >= 1000 ? `${value} ms (${formatMillisecondsReadable(value)})` : `${value} ms`
}

const BYTE_UNITS = ['KiB', 'MiB', 'GiB'] as const

/**
 * The readable form shown beside a byte value: "1 MiB", "100 KiB". Empty
 * under 1 KiB or for a non-finite value, where it adds nothing.
 */
export function formatBytesReadable(value: number | null | undefined): string {
  if (value === undefined || value === null || !Number.isFinite(value) || Math.abs(value) < 1024) return ''
  let scaled = value / 1024
  let unit = 0
  while (Math.abs(scaled) >= 1024 && unit < BYTE_UNITS.length - 1) {
    scaled /= 1024
    unit++
  }
  return `${scaled.toFixed(2).replace(/\.?0+$/, '')} ${BYTE_UNITS[unit]}`
}

/** A byte value with a readable hint, as in "1048576 bytes (1 MiB)". */
export function formatBytesWithHint(value: number): string {
  const readable = formatBytesReadable(value)
  return readable ? `${value} bytes (${readable})` : `${value} ${value === 1 ? 'byte' : 'bytes'}`
}

/**
 * A number in its catalog unit with the readable hint every runtime surface
 * shows: "45000 ms (45 s)", "1048576 bytes (1 MiB)". A number in another (or
 * no) unit reads as itself.
 */
export function formatRuntimeUnitValue(value: number, unit: string | undefined): string {
  if (unit === 'ms') return formatMillisecondsWithHint(value)
  if (unit === 'bytes') return formatBytesWithHint(value)
  return String(value)
}

/** The readable hint alone for a value in its catalog unit ("45 s", "1 MiB"), or empty. */
export function runtimeUnitReadableHint(value: number | null | undefined, unit: string | undefined): string {
  if (unit === 'ms') return value !== undefined && value !== null && Math.abs(value) >= 1000 ? formatMillisecondsReadable(value) : ''
  if (unit === 'bytes') return formatBytesReadable(value)
  return ''
}

/** A millisecond range with a readable hint, as in "1000–5000 ms (1–5 s)". */
export function formatMillisecondsRangeWithHint(minMs: number | null | undefined, maxMs: number | null | undefined): string {
  const min = minMs ?? 0
  const max = maxMs ?? 0
  const range = `${min}–${max} ms`
  return Math.max(Math.abs(min), Math.abs(max)) >= 1000 ? `${range} (${formatMillisecondsAsSecondsValue(min)}–${formatMillisecondsAsSecondsValue(max)} s)` : range
}

export function formatMillisecondsAsSecondsDuration(valueMs: number | null | undefined, fallbackMs = 0): string {
  const seconds = formatMillisecondsAsSecondsValue(valueMs, fallbackMs)
  return `${seconds} ${seconds === '1' ? 'second' : 'seconds'}`
}

export function formatMillisecondsRangeAsSecondsDuration(
  minMs: number | null | undefined,
  maxMs: number | null | undefined,
): string {
  return `${formatMillisecondsAsSecondsValue(minMs)}–${formatMillisecondsAsSecondsValue(maxMs)} seconds`
}

export function formatPacingTiming(pacing?: RuntimePacingTiming | null): string | null {
  if (!pacing?.type) return null
  if (pacing.type === 'none') return 'None'
  if (pacing.type === 'fixed_delay') {
    return `Fixed delay · ${formatMillisecondsWithHint(pacing.delay_ms)}`
  }
  if (pacing.type === 'fixed_interval') {
    return `Fixed interval · ${formatMillisecondsWithHint(pacing.interval_ms)}`
  }
  if (pacing.type === 'random_delay') {
    return `Random delay · ${formatMillisecondsRangeWithHint(pacing.min_delay_ms, pacing.max_delay_ms)}`
  }
  if (pacing.type === 'random_interval') {
    return `Random interval · ${formatMillisecondsRangeWithHint(pacing.min_interval_ms, pacing.max_interval_ms)}`
  }
  if (pacing.type === 'tps') return `Target TPS · ${pacing.tps || 0}`
  return pacing.type.replace(/_/g, ' ')
}

const THINK_TIME_TYPE_LABELS: Readonly<Record<string, string>> = {
  fixed: 'Fixed', gaussian: 'Gaussian', uniform: 'Uniform', exponential: 'Exponential',
}

/** A think time policy as summaries write it: its option label and mean, "Fixed · 3000 ms (3 s)". */
export function formatThinkTimeMean(type: string | undefined, meanMs: number | undefined): string {
  const kind = type || 'fixed'
  const words = kind.replace(/_/g, ' ')
  return `${THINK_TIME_TYPE_LABELS[kind] ?? words.charAt(0).toUpperCase() + words.slice(1)} · ${formatMillisecondsWithHint(meanMs ?? 0)}`
}
