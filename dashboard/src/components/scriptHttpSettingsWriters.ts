import type { ScriptDefinition } from '../types/scripts'

type ScriptHTTPSettings = NonNullable<ScriptDefinition['config']['http']>

/**
 * The HTTP settings the HTTP Transport and Browser Emulation sections share:
 * the HTTP block with the cache toggle read from browser emulation (its
 * canonical switch once set), and writers that keep the two in step.
 */
export function scriptHTTPSettingsWriters(script: ScriptDefinition, updateField: (path: string, value: unknown) => void) {
  const httpSettingsValue = {
    ...(script.config.http || {}),
    // Unset (neither path stored) stays undefined, so the cache control can
    // show and return to the engine default.
    cache_enabled: script.config.browser_emulation?.cache?.simulate_cache ?? script.config.http?.cache_enabled,
  }
  const updateBrowserEmulationCache = (patch: Record<string, unknown>) => {
    const cache = Object.fromEntries(
      Object.entries({ ...(script.config.browser_emulation?.cache || {}), ...patch }).filter(([, value]) => value !== undefined),
    )
    const next: Record<string, unknown> = { ...(script.config.browser_emulation || {}) }
    if (Object.keys(cache).length > 0) next.cache = cache
    else delete next.cache
    updateField('config.browser_emulation', Object.keys(next).length > 0 ? next : undefined)
  }
  const updateHTTPSettings = (patch: Partial<ScriptHTTPSettings>) => {
    updateField('config.http', { ...script.config.http, ...patch })
    if (Object.prototype.hasOwnProperty.call(patch, 'cache_enabled')) {
      updateBrowserEmulationCache(patch.cache_enabled
        ? { simulate_cache: true }
        : {
            // Default (unset) leaves both cache switches unset; Disabled pins off.
            simulate_cache: patch.cache_enabled === undefined ? undefined : false,
            cache_content_urls: undefined,
            check_newer_versions: undefined,
          })
    }
  }
  return { httpSettingsValue, updateBrowserEmulationCache, updateHTTPSettings }
}
