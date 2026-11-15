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
    cache_enabled: script.config.browser_emulation?.cache?.simulate_cache ?? script.config.http?.cache_enabled ?? false,
  }
  const updateBrowserEmulationCache = (patch: Record<string, unknown>) => {
    updateField('config.browser_emulation', {
      ...(script.config.browser_emulation || {}),
      cache: { ...(script.config.browser_emulation?.cache || {}), ...patch },
    })
  }
  const updateHTTPSettings = (patch: Partial<ScriptHTTPSettings>) => {
    updateField('config.http', { ...script.config.http, ...patch })
    if (Object.prototype.hasOwnProperty.call(patch, 'cache_enabled')) {
      updateBrowserEmulationCache(patch.cache_enabled
        ? { simulate_cache: true }
        : {
            simulate_cache: false,
            cache_content_urls: undefined,
            check_newer_versions: undefined,
          })
    }
  }
  return { httpSettingsValue, updateBrowserEmulationCache, updateHTTPSettings }
}
