// HTTP proxy mode values and how a stored mode is read. This module imports
// nothing: proxyCredentialSecrets.ts uses it on the Scripts library route,
// whose bundle budget the runtime-settings catalog imports would exceed.

/** HTTP proxy modes, with one wording on the Author, scenario and debugger surfaces. */
export const PROXY_MODE_OPTIONS: readonly { value: string; label: string }[] = [
  { value: 'none', label: 'No proxy' },
  { value: 'system', label: 'System / environment proxy' },
  { value: 'pac', label: 'PAC script' },
  { value: 'custom', label: 'Custom proxy' },
]

/**
 * A stored proxy mode as the engine reads it (applyProxy in
 * pkg/protocol/http/config.go): case and surrounding spaces do not matter.
 */
export function normalizedProxyMode(mode: unknown): string {
  return typeof mode === 'string' ? mode.trim().toLowerCase() : ''
}

/** The stored mode when the engine does not know it. The engine then uses no proxy. */
export function unknownProxyMode(mode: unknown): string {
  const known = normalizedProxyMode(mode)
  return known === '' || PROXY_MODE_OPTIONS.some(option => option.value === known) ? '' : String(mode).trim()
}

/**
 * The Author view's option for an unset proxy mode, naming what applies: the
 * script's own proxy URL, else the fleet default (applyProxy in
 * pkg/protocol/http/config.go). An unknown default is not guessed.
 */
export function unsetProxyModeLabel(hasProxyURL: boolean, fleetDefault: 'none' | 'system' | undefined): string {
  if (hasProxyURL) return 'Default (custom proxy URL)'
  if (fleetDefault === 'system') return 'Default (system proxy)'
  if (fleetDefault === 'none') return 'Default (no proxy)'
  return 'Default'
}
