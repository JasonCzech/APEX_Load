// Small, self-contained parse/format helpers for the per-group runtime tabs
// (list and key=value fields). Kept separate so the Web/HTTP tab and any future
// tab can share them without depending on the Script Editor's internals.

/**
 * Render an inherited value for an input placeholder. Returns the value as a
 * string, or the fallback when nothing is inherited (undefined/null/empty) so a
 * field's placeholder shows the actual inherited value instead of a bare label.
 */
/**
 * The placeholder of an override field that inherits: one format on every
 * override surface, "Inherit (<value>)" with the value the layers below
 * resolve to. With nothing below, the caller's description of what then
 * applies, else "Inherit (not set)".
 */
export function inheritedPlaceholder(value: unknown, fallback = INHERIT_NOT_SET): string {
  return value === undefined || value === null || value === '' ? fallback : inheritLabel(value)
}

/** What an inheriting override shows when no layer below sets the field. */
export const INHERIT_NOT_SET = 'Inherit (not set)'

/**
 * "Inherit (<value>)": an inheriting override's option or placeholder with the
 * value it resolves to, named by its option label when the select offers one
 * (Inherit (Random percentage), not Inherit (random_percentage)).
 */
export function inheritLabel(value: unknown, options?: ReadonlyArray<{ value: string; label: string }>): string {
  if (value === undefined || value === null || value === '') return INHERIT_NOT_SET
  const option = options?.find(candidate => candidate.value === String(value))
  return `Inherit (${option ? option.label : String(value)})`
}

/** Join a string array for display in a single-line comma input. */
export function formatList(values?: string[]): string {
  return values && values.length ? values.join(', ') : ''
}

/** Parse a comma- or newline-separated list into a trimmed, non-empty string array. */
export function parseList(raw: string): string[] {
  return raw
    .split(/[,\n]/)
    .map(value => value.trim())
    .filter(Boolean)
}

/** Render a string→string map as `key=value` lines for a textarea. */
export function formatKeyValues(map?: Record<string, string>): string {
  if (!map) return ''
  return Object.entries(map)
    .map(([key, value]) => `${key}=${value}`)
    .join('\n')
}

/** Parse `key=value` lines (one per line) into a string→string map. */
export function parseKeyValues(raw: string): Record<string, string> {
  const out: Record<string, string> = {}
  raw
    .split('\n')
    .map(line => line.trim())
    .filter(Boolean)
    .forEach(line => {
      const idx = line.indexOf('=')
      if (idx > 0) {
        out[line.slice(0, idx).trim()] = line.slice(idx + 1).trim()
      }
    })
  return out
}

/**
 * A whole-number field's typed value: empty is unset (the field inherits), a
 * fraction drops its decimals (the Go field is an int, so 2.5 would be refused
 * on save), and the value is kept within [min, max].
 */
export function parseIntegerInput(raw: string, min = 0, max?: number): number | undefined {
  if (raw.trim() === '') return undefined
  const parsed = Number(raw)
  if (!Number.isFinite(parsed)) return undefined
  const whole = Math.max(min, Math.trunc(parsed))
  return max === undefined ? whole : Math.min(max, whole)
}
