import { useEffect, useState } from 'react'
import { request } from '../hooks/apiClient'
import type { ScriptConfig } from '../types/scripts'

// The engine's own defaults for the debugger's read-only Run configuration and
// its session override editor: the values a run applies when the script leaves
// a field unset, served by GET /api/v1/dsl/config-defaults (dsl.DefaultScriptConfig).

/**
 * Shown only until (or if) the controller answers: the same values as
 * pkg/protocol/httpcontract/limits.go and pkg/dsl/defaults.go, so an unreachable endpoint never shows
 * a wrong default.
 */
export const ENGINE_DEFAULTS_FALLBACK: ScriptConfig = {
  base_url: '',
  think_time: { type: 'none' },
  pacing: { type: 'none' },
  http: {
    max_conns_per_host: 100,
    keep_alive: true,
    connect_timeout_ms: 30000,
    request_timeout_ms: 60000,
    tls_timeout_ms: 10000,
    idle_timeout_ms: 90000,
    tls: { min_version: '1.2' },
    max_redirects: 10,
    cookies_enabled: true,
  },
  // pkg/dsl/defaults.go; continue_on_error stays unset there on purpose.
  error_handling: { max_retries: 0, retry_delay_ms: 1000, retry_backoff: 'fixed' },
}

/**
 * The proxy mode of a script that sets neither a proxy mode nor a proxy URL
 * (the controller's APEXLOAD_HTTP_PROXY_MODE_DEFAULT). Undefined until the
 * controller answers, or when it predates the field.
 */
export type HttpProxyModeDefault = 'none' | 'system' | undefined

let cached: ScriptConfig | null = null
let cachedProxyModeDefault: HttpProxyModeDefault
let pending: Promise<ScriptConfig> | null = null

export function loadEngineConfigDefaults(): Promise<ScriptConfig> {
  if (cached) return Promise.resolve(cached)
  if (!pending) {
    pending = request<{ config: ScriptConfig; http_proxy_mode_default?: string }>('/dsl/config-defaults')
      .then(response => {
        if (!response?.config || typeof response.config !== 'object') throw new Error('config defaults unavailable')
        const mode = response.http_proxy_mode_default
        cachedProxyModeDefault = mode === 'none' || mode === 'system' ? mode : undefined
        cached = response.config
        return cached
      })
      .finally(() => { pending = null })
  }
  return pending
}

/** Test hook: forget the cached defaults. */
export function resetEngineConfigDefaultsCache() {
  cached = null
  cachedProxyModeDefault = undefined
  pending = null
}

/** The fleet's default proxy mode, or undefined while it is unknown. */
export function useHttpProxyModeDefault(): HttpProxyModeDefault {
  const [mode, setMode] = useState<HttpProxyModeDefault>(() => cachedProxyModeDefault)
  useEffect(() => {
    let active = true
    loadEngineConfigDefaults().then(() => { if (active) setMode(cachedProxyModeDefault) }).catch(() => {})
    return () => { active = false }
  }, [])
  return mode
}

/** The engine defaults, or the fallback until they load (and when they cannot). */
export function useEngineConfigDefaults(): ScriptConfig {
  const [defaults, setDefaults] = useState<ScriptConfig>(() => cached ?? ENGINE_DEFAULTS_FALLBACK)
  useEffect(() => {
    if (cached) return // already loaded
    let active = true
    loadEngineConfigDefaults().then(config => { if (active) setDefaults(config) }).catch(() => {})
    return () => { active = false }
  }, [])
  return defaults
}
