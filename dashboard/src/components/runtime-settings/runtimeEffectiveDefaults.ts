import { runtimeConfigField } from '../../types/generated/runtimeConfigCatalog'

// What the engine runs a field with while no layer sets it. The catalog
// default is that value for most fields; a zero-sentinel field's catalog
// default is 0, which means a built-in value the catalog does not name.

/** Zero-sentinel fields and the value the engine applies for 0 or unset. */
const ZERO_SENTINEL_DEFAULTS: Readonly<Record<string, number | string>> = {
  // pkg/engine/vuser_execute.go defaultRetryAfterCap (60 s).
  'error_handling.retry_after_max_ms': 60000,
  // pkg/engine/vuser_resolve.go: 0 keeps the engine's retained-evidence bound.
  'log.max_response_bytes': 'engine bound',
}

/**
 * The value a field runs with when no layer sets it: a zero-sentinel field's
 * built-in value, else the catalog default (undefined when the catalog has none).
 * The config. prefix is optional.
 */
export function runtimeFieldEffectiveDefault(path: string): unknown {
  const key = path.startsWith('config.') ? path.slice('config.'.length) : path
  return Object.prototype.hasOwnProperty.call(ZERO_SENTINEL_DEFAULTS, key) ? ZERO_SENTINEL_DEFAULTS[key] : runtimeConfigField(key)?.default
}

/** "Default (<value>)" for a field's empty option or placeholder, else "Default" when the value is not known. */
export function defaultValueLabel(path: string, format: (value: unknown) => string = String): string {
  const value = runtimeFieldEffectiveDefault(path)
  return value === undefined || value === null || value === '' ? 'Default' : `Default (${format(value)})`
}
