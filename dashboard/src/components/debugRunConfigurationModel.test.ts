import { describe, expect, it } from 'vitest'

import type { ScriptConfig } from '../types/scripts'
import type { BrowserReplayReport } from '../types/replay'
import { DEFAULT_REPLAY_OPTIONS } from './scriptEditorState'
import {
  debugHttpRunConfiguration,
  debugRunConfiguration,
  debugPacingLabel,
  debugRetriesLabel,
  debugRunSourceLabel,
  debugRunTarget,
  debugSessionBaseURL,
  debugSessionOverridesLabel,
  debugThinkTimeLabel,
} from './debugRunConfigurationModel'
import { setSessionOverride } from './debugSessionOverrides'
import { debugSessionOverrideRunRows } from './debugSessionOverrideRunRowsModel'
import { DEBUG_OVERRIDE_FIELDS } from './debugSessionOverrideFields'

const ENGINE: ScriptConfig = {
  base_url: '',
  http: { request_timeout_ms: 60000, connect_timeout_ms: 30000, tls_timeout_ms: 10000, max_conns_per_host: 100, max_redirects: 10, keep_alive: true, cookies_enabled: true, tls: { min_version: '1.2' } },
}

describe('debug run configuration', () => {
  it('lists the session override paths, never their values, in the run comparison configuration', () => {
    const runtimeOverrides = setSessionOverride(setSessionOverride(undefined, 'http.request_timeout_ms', 5000), 'http.auth.password', 'literal-session-password')
    const record = { id: 'run', options: { ...DEFAULT_REPLAY_OPTIONS, runtimeOverrides }, breakpoints: [], target: 'https://api.test', draft: false, failurePolicy: 'Stop' }
    const configuration = debugRunConfiguration(record, { runtime_profile: { name: 'debug trace' } } as BrowserReplayReport)
    expect(configuration.sessionOverridePaths).toEqual(['http.request_timeout_ms', 'http.auth.password'])
    expect(JSON.stringify(configuration)).not.toContain('literal-session-password')
    expect(debugRunConfiguration({ ...record, options: DEFAULT_REPLAY_OPTIONS }, {} as BrowserReplayReport).sessionOverridePaths).toEqual([])
  })

  it('shows the engine defaults for unset HTTP fields, not stale literals', () => {
    const http = debugHttpRunConfiguration({ script: { base_url: '' }, engine: ENGINE })
    expect(http.timeouts).toBe('Request timeout: 60000 ms (60 s) · Connect timeout: 30000 ms (30 s) · TLS handshake timeout: 10000 ms (10 s)')
    expect(http.connections).toBe('Keep connections alive: on · Maximum redirects: 10 · Maximum connections per host: 100')
    expect(http.tls).toBe('Minimum TLS version: 1.2')
  })

  it('falls back to the engine contract values while the defaults are unavailable', () => {
    const http = debugHttpRunConfiguration({ script: { base_url: '' } })
    expect(http.timeouts).toBe('Request timeout: 60000 ms (60 s) · Connect timeout: 30000 ms (30 s) · TLS handshake timeout: 10000 ms (10 s)')
    expect(http.connections).toContain('Maximum connections per host: 100')
  })

  it('takes the engine endpoint values over the fallback', () => {
    const http = debugHttpRunConfiguration({ script: { base_url: '' }, engine: { base_url: '', http: { request_timeout_ms: 61000, connect_timeout_ms: 31000 } } })
    expect(http.timeouts).toBe('Request timeout: 61000 ms (61 s) · Connect timeout: 31000 ms (31 s) · TLS handshake timeout: 10000 ms (10 s)')
  })

  it('marks values a session override supplies and keeps script values', () => {
    const session = setSessionOverride(setSessionOverride(undefined, 'http.request_timeout_ms', 5000), 'http.keep_alive', false)
    const http = debugHttpRunConfiguration({ session, script: { base_url: '', http: { connect_timeout_ms: 2500 } }, engine: ENGINE })
    expect(http.timeouts).toBe('Request timeout: 5000 ms (5 s) (session override) · Connect timeout: 2500 ms (2.5 s) · TLS handshake timeout: 10000 ms (10 s)')
    expect(http.connections).toContain('Keep connections alive: off (session override)')
  })

  it('reads the script simulate_cache as the effective HTTP cache state', () => {
    const http = debugHttpRunConfiguration({ script: { base_url: '', browser_emulation: { cache: { simulate_cache: true } } }, engine: ENGINE })
    expect(http.cookies).toContain('Enable HTTP response cache: enabled')
    const off = debugHttpRunConfiguration({ script: { base_url: '', http: { cache_enabled: true }, browser_emulation: { cache: { simulate_cache: false } } }, engine: ENGINE })
    expect(off.cookies).toContain('Enable HTTP response cache: disabled')
  })

  it('lets a session HTTP cache override win over the script simulate_cache', () => {
    const session = setSessionOverride(undefined, 'http.cache_enabled', false)
    const http = debugHttpRunConfiguration({ session, script: { base_url: '', browser_emulation: { cache: { simulate_cache: true } } }, engine: ENGINE })
    expect(http.cookies).toContain('Enable HTTP response cache: disabled (session override)')
  })

  it('shows the engine default, not 0 ms, for a zero timeout or max conns/host', () => {
    let session = setSessionOverride(undefined, 'http.request_timeout_ms', 0)
    session = setSessionOverride(session, 'http.max_conns_per_host', 0)
    const http = debugHttpRunConfiguration({ session, script: { base_url: '', http: { connect_timeout_ms: 0 } }, engine: ENGINE })
    expect(http.timeouts).toBe('Request timeout: 60000 ms (60 s) (0 = engine default) (session override) · Connect timeout: 30000 ms (30 s) (0 = engine default) · TLS handshake timeout: 10000 ms (10 s)')
    expect(http.connections).toContain('Maximum connections per host: 100 (0 = engine default) (session override)')
  })

  it('never shows proxy credentials', () => {
    const http = debugHttpRunConfiguration({ script: { base_url: '', http: { proxy_mode: 'custom', proxy: { url: 'http://user:pass@proxy.test:8080' } } }, engine: ENGINE })
    expect(http.proxy).toBe('Custom proxy (http://***@proxy.test:8080)')
  })

  it('shows a proxy URL without a proxy mode as the custom proxy the engine uses', () => {
    expect(debugHttpRunConfiguration({ script: { base_url: '', http: { proxy: { url: 'http://p.test:8080' } } }, engine: ENGINE }).proxy).toBe('Custom proxy (http://p.test:8080)')
    expect(debugHttpRunConfiguration({ script: { base_url: '' }, engine: ENGINE }).proxy).toBe('Default')
    expect(debugHttpRunConfiguration({ script: { base_url: '' }, engine: ENGINE, httpProxyModeDefault: 'none' }).proxy).toBe('No proxy (fleet default)')
    expect(debugHttpRunConfiguration({ script: { base_url: '' }, engine: ENGINE, httpProxyModeDefault: 'system' }).proxy).toBe('System / environment proxy (fleet default)')
    expect(debugHttpRunConfiguration({ script: { base_url: '', http: { proxy_mode: 'none' } }, engine: ENGINE, httpProxyModeDefault: 'system' }).proxy).toBe('No proxy')
    expect(debugHttpRunConfiguration({ script: { base_url: '', http: { proxy_mode: 'none', proxy: { url: 'http://p.test:8080' } } }, engine: ENGINE }).proxy).toBe('No proxy (http://p.test:8080)')
    expect(debugHttpRunConfiguration({ script: { base_url: '', http: { proxy_mode: 'wpad' } }, engine: ENGINE, httpProxyModeDefault: 'system' }).proxy).toBe('Unknown (wpad), used as no proxy')
    expect(debugHttpRunConfiguration({ script: { base_url: '', http: { proxy_mode: 'NONE' } }, engine: ENGINE, httpProxyModeDefault: 'system' }).proxy).toBe('No proxy')
    const session = setSessionOverride(undefined, 'http.proxy.url', 'http://session-proxy.test:3128')
    expect(debugHttpRunConfiguration({ session, script: { base_url: '' }, engine: ENGINE }).proxy).toBe('Custom proxy (http://session-proxy.test:3128 (session override))')
  })

  it('lets browser emulation cache simulation decide the HTTP cache, as the engine does', () => {
    expect(debugHttpRunConfiguration({ script: { base_url: '', browser_emulation: { cache: { simulate_cache: true } } }, engine: ENGINE }).cookies).toMatch(/Enable HTTP response cache: enabled$/)
    expect(debugHttpRunConfiguration({ script: { base_url: '', http: { cache_enabled: true }, browser_emulation: { cache: { simulate_cache: false } } }, engine: ENGINE }).cookies).toMatch(/Enable HTTP response cache: disabled$/)
    expect(debugHttpRunConfiguration({ script: { base_url: '', http: { cache_enabled: true } }, engine: ENGINE }).cookies).toMatch(/Enable HTTP response cache: enabled$/)
  })

  it('shows the 1 s retry delay the engine applies for a zero or unset delay', () => {
    let session = setSessionOverride(undefined, 'error_handling.max_retries', 2)
    session = setSessionOverride(session, 'error_handling.retry_delay_ms', 0)
    expect(debugRetriesLabel({ session, script: { base_url: '' }, engine: { base_url: '', error_handling: { retry_delay_ms: 1000, retry_backoff: 'fixed' } } })).toBe('2 (1000 ms (1 s) (0 = engine default), Fixed backoff) (session override)')
    expect(debugRetriesLabel({ script: { base_url: '', error_handling: { max_retries: 1, retry_delay_ms: 0 } } })).toBe('1 (1000 ms (1 s) (0 = engine default), Fixed backoff)')
    // The defaults endpoint is unreachable: the fallback still names the engine delay.
    expect(debugRetriesLabel({ script: { base_url: '', error_handling: { max_retries: 1 } } })).toBe('1 (1000 ms (1 s), Fixed backoff)')
    expect(DEBUG_OVERRIDE_FIELDS.find(field => field.path === 'error_handling.retry_delay_ms')?.min).toBe(1)
  })

  it('lists each session override with its label and value, credentials hidden, and counts them in the source', () => {
    let session = setSessionOverride(undefined, 'http.user_agent', 'apex-debug/1.0')
    session = setSessionOverride(session, 'http.auth.password', 'literal-session-password')
    session = setSessionOverride(session, 'http.default_headers.X-Env', 'staging')
    const rows = debugSessionOverrideRunRows(session)
    expect(rows.map(row => row.path)).toEqual(['http.user_agent', 'http.auth.password', 'http.default_headers.X-Env'])
    expect(rows.every(row => !row.label.includes('http.'))).toBe(true)
    expect(rows[2].label).toContain('X-Env')
    expect(rows[0].value).toBe('apex-debug/1.0')
    expect(rows[1].value).toBe('Set (hidden)')
    expect(rows[2].value).toBe('staging')
    expect(JSON.stringify(rows)).not.toContain('literal-session-password')
    expect(debugRunSourceLabel(false, session)).toBe('Script settings + 3 session overrides')
    expect(debugRunSourceLabel(true, setSessionOverride(undefined, 'base_url', 'https://x.test'))).toBe('Unsaved draft + 1 session override')
    expect(debugRunSourceLabel(false, undefined)).toBe('Script settings')
  })

  it('labels pacing as skipped in a single-VUser debug replay', () => {
    expect(debugPacingLabel({ base_url: '' })).toBe('Skipped in single-VUser debug replay')
    expect(debugPacingLabel({ base_url: '', pacing: { type: 'fixed_delay', delay_ms: 2000 } })).toMatch(/^Skipped in single-VUser debug replay \(script: .+\)$/)
  })

  it('shows the session base URL, retries and the override list', () => {
    const session = setSessionOverride(setSessionOverride(undefined, 'base_url', 'https://staging.test'), 'error_handling.max_retries', 2)
    expect(debugSessionBaseURL({ session, script: { base_url: 'https://prod.test' } })).toBe('https://staging.test (session override)')
    expect(debugSessionBaseURL({ script: { base_url: 'https://prod.test' } })).toBeUndefined()
    expect(debugRetriesLabel({ session, script: { base_url: '', error_handling: { retry_delay_ms: 100 } } })).toBe('2 (100 ms, Fixed backoff) (session override)')
    expect(debugRetriesLabel({ script: { base_url: '' } })).toBe('0')
    expect(debugSessionOverridesLabel(session)).toBe('2 settings')
    expect(debugSessionOverridesLabel(undefined)).toBe('None')
  })

  it('lays session think-time overrides over the script think time', () => {
    const session = setSessionOverride(setSessionOverride(undefined, 'think_time.type', 'fixed'), 'think_time.mean_ms', 250)
    const label = debugThinkTimeLabel({ session, script: { base_url: '', think_time: { type: 'none' } } }, false)
    expect(label).toContain('(session override)')
    expect(label).toContain('Fixed · 250 ms')
    expect(debugThinkTimeLabel({ session, script: { base_url: '' } }, true)).toMatch(/^Ignored for debug \(/)
  })

  it('records the session base URL override as the run target, without credentials', () => {
    const script: ScriptConfig = { base_url: 'https://api.example.com' }
    expect(debugRunTarget(undefined, script)).toBe('https://api.example.com')
    expect(debugRunTarget(undefined, { base_url: '' })).toBe('Action-specific targets')
    expect(debugRunTarget(setSessionOverride(undefined, 'base_url', 'https://staging.example.test'), script)).toBe('https://staging.example.test')
    const withCredentials = debugRunTarget(setSessionOverride(undefined, 'base_url', 'https://user:hunter2@staging.example.test'), { base_url: '' })
    expect(withCredentials).toContain('staging.example.test')
    expect(withCredentials).not.toContain('hunter2')
    // An override of some other field keeps the script's base URL.
    expect(debugRunTarget(setSessionOverride(undefined, 'log.level', 'debug'), script)).toBe('https://api.example.com')
    // The script's own base URL is recorded without credentials too.
    const scriptCredentials = debugRunTarget(undefined, { base_url: 'https://user:secret@api.example.test' })
    expect(scriptCredentials).toContain('api.example.test')
    expect(scriptCredentials).not.toContain('secret')
    expect(scriptCredentials).not.toContain('user:')
  })

  it('reports script pacing for multi-VUser debug runs instead of skipping it', () => {
    const configWithPacing: ScriptConfig = {
      base_url: '',
      pacing: { type: 'fixed_interval', interval_ms: 1500 },
    }
    expect(debugPacingLabel(configWithPacing, false)).toContain('Skipped in single-VUser debug replay')
    expect(debugPacingLabel(configWithPacing, true)).not.toContain('Skipped')
    expect(debugPacingLabel(configWithPacing, true)).toContain('1.5')
    expect(debugPacingLabel({ base_url: '' }, true)).toBe('None')

    const pacingSession = setSessionOverride(setSessionOverride(undefined, 'pacing.type', 'fixed_delay', true), 'pacing.delay_ms', 500, true)
    const effective = debugPacingLabel({ session: pacingSession, script: { base_url: '' } }, true)
    expect(effective).toContain('Fixed delay')
    expect(effective).toContain('500 ms')
    expect(effective).toContain('(session override)')

    const concRecord = {
      id: 'conc-1',
      options: { ...DEFAULT_REPLAY_OPTIONS, runtimeOverrides: pacingSession },
      breakpoints: [],
      target: 'https://api.test',
      draft: false,
      failurePolicy: 'Stop',
      concurrency: { vusers: 4, stop: { mode: 'iterations' as const, iterations_per_vuser: 2 }, ramp_up_seconds: 0, think_time: 'script' as const, capture: { sampled_vusers: 2 } },
    }
    expect(debugRunConfiguration(concRecord, {} as BrowserReplayReport).sessionOverridePaths).toEqual(['pacing.type', 'pacing.delay_ms'])
    expect(debugRunConfiguration({ ...concRecord, concurrency: undefined }, {} as BrowserReplayReport).sessionOverridePaths).toEqual([])
  })
})
