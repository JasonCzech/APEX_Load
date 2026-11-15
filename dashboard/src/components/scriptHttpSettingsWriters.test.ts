import { describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { scriptHTTPSettingsWriters } from './scriptHttpSettingsWriters'

function script(config: Partial<ScriptDefinition['config']>): ScriptDefinition {
  return { name: 'HTTP', version: '1.0', protocol: 'http', config: { base_url: 'https://example.test', ...config }, actions: [] }
}

describe('scriptHTTPSettingsWriters', () => {
  it('reads the cache toggle from browser emulation once it sets simulate_cache', () => {
    const update = vi.fn()
    expect(scriptHTTPSettingsWriters(script({ http: { cache_enabled: false }, browser_emulation: { cache: { simulate_cache: true } } }), update).httpSettingsValue.cache_enabled).toBe(true)
    expect(scriptHTTPSettingsWriters(script({ http: { cache_enabled: true } }), update).httpSettingsValue.cache_enabled).toBe(true)
    // Neither block sets it: unset, so the control shows the engine default.
    expect(scriptHTTPSettingsWriters(script({}), update).httpSettingsValue.cache_enabled).toBeUndefined()
  })

  it('turns the cache off in both blocks and drops the cache options that need it', () => {
    const update = vi.fn()
    const { updateHTTPSettings } = scriptHTTPSettingsWriters(script({
      http: { page_timeout_ms: 1000 },
      browser_emulation: { mode: 'specific', cache: { simulate_cache: true, cache_content_urls: true, check_newer_versions: true } },
    }), update)
    updateHTTPSettings({ cache_enabled: false })
    expect(update).toHaveBeenCalledWith('config.http', { page_timeout_ms: 1000, cache_enabled: false })
    expect(update).toHaveBeenCalledWith('config.browser_emulation', {
      mode: 'specific',
      cache: { simulate_cache: false, cache_content_urls: undefined, check_newer_versions: undefined },
    })
  })

  it('leaves browser emulation alone for an edit that does not touch the cache', () => {
    const update = vi.fn()
    scriptHTTPSettingsWriters(script({}), update).updateHTTPSettings({ page_timeout_ms: 2000 })
    expect(update).toHaveBeenCalledTimes(1)
  })
})
