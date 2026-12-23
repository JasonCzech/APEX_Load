import type { BrowserReplayReport } from '../types/replay'
import type { PacingConfig, ScriptConfig, ThinkTimeConfig } from '../types/scripts'
import type { DebugRunRecord } from './debuggerExperience'
import { formatOverrideValue } from './runtime-settings/scenarioOverrideValues'
import { effectiveRuntimeSection, isFieldOverridden } from './runtimeSettingsModel'
import { ENGINE_RETRY_DELAY_MS, formatMillisecondsWithHint, formatPacingTiming } from './runtimeTiming'
import { PROXY_MODE_OPTIONS, normalizedProxyMode, unknownProxyMode, RETRY_BACKOFF_OPTIONS } from './runtime-settings/scenarioOverrideOptions'
import { runtimeConfigFieldLabel } from '../types/generated/runtimeConfigCatalog'
import { effectiveThinkTimeLabel } from './runtimeWorkspaceModel'
import { ENGINE_DEFAULTS_FALLBACK } from './debugEngineDefaults'
import {
  DEBUG_PACING_SKIPPED_LABEL,
  effectiveDebugValue,
  sessionOverridePaths,
  sessionRuntimeOverrides,
  type DebugSessionOverrideDraft,
} from './debugSessionOverrides'

// The debugger's read-only Run configuration: each value resolved session
// override → script → engine default (GET /api/v1/dsl/config-defaults), so an
// unset field shows what the engine really applies, and a session override is
// marked as such.

export interface DebugRunConfigurationLayers {
  session?: DebugSessionOverrideDraft
  script: ScriptConfig
  engine?: ScriptConfig
  /** The fleet's proxy mode for a script that sets none; undefined while unknown. */
  httpProxyModeDefault?: 'none' | 'system'
}

export const SESSION_OVERRIDE_MARK = ' (session override)'

/** Note on a value whose layer set 0, which these fields treat as the engine default. */
export const ZERO_ENGINE_DEFAULT_MARK = ' (0 = engine default)'

// dsl.HTTPConfig omitempty ints where 0 means "use the engine default".
const ZERO_MEANS_ENGINE_DEFAULT = new Set([
  'http.request_timeout_ms',
  'http.connect_timeout_ms',
  'http.tls_timeout_ms',
  'http.idle_timeout_ms',
  'http.max_conns_per_host',
  // The engine waits 1 s before a retry when the delay is 0 (pkg/engine vuser_execute.go).
  'error_handling.retry_delay_ms',
])

interface Resolved { value: unknown; session: boolean; zeroDefault?: boolean }

function engineValue(path: string, layers: DebugRunConfigurationLayers): unknown {
  const engine = effectiveDebugValue(path, { engine: layers.engine ?? ENGINE_DEFAULTS_FALLBACK }).value
  return engine === undefined ? effectiveDebugValue(path, { engine: ENGINE_DEFAULTS_FALLBACK }).value : engine
}

export function resolveDebugRunValue(path: string, layers: DebugRunConfigurationLayers): Resolved {
  const resolved = effectiveDebugValue(path, { session: layers.session, script: layers.script, engine: layers.engine ?? ENGINE_DEFAULTS_FALLBACK })
  const session = resolved.provenance === 'session_override'
  if (ZERO_MEANS_ENGINE_DEFAULT.has(path) && resolved.value === 0 && resolved.provenance !== 'engine_default') {
    return { value: engineValue(path, layers), session, zeroDefault: true }
  }
  const value = resolved.value === undefined && resolved.provenance === 'engine_default'
    ? effectiveDebugValue(path, { engine: ENGINE_DEFAULTS_FALLBACK }).value
    : resolved.value
  return { value, session }
}

function shown(resolved: Resolved, text: string): string {
  const zero = resolved.zeroDefault ? ZERO_ENGINE_DEFAULT_MARK : ''
  return resolved.session ? `${text}${zero}${SESSION_OVERRIDE_MARK}` : `${text}${zero}`
}

function ms(path: string, layers: DebugRunConfigurationLayers): string {
  const resolved = resolveDebugRunValue(path, layers)
  return shown(resolved, typeof resolved.value === 'number' ? formatMillisecondsWithHint(resolved.value) : 'not set')
}

/** A row part named by the catalog label of its path, as every runtime surface names it: "Maximum redirects: 10". */
function named(path: string, text: string): string {
  return `${runtimeConfigFieldLabel(path) ?? path}: ${text}`
}

function onOff(path: string, layers: DebugRunConfigurationLayers, on: string, off: string, unset: boolean): string {
  const resolved = resolveDebugRunValue(path, layers)
  const value = resolved.value === undefined || resolved.value === null ? unset : Boolean(resolved.value)
  return shown(resolved, value ? on : off)
}

function plain(path: string, layers: DebugRunConfigurationLayers, unset: string): string {
  const resolved = resolveDebugRunValue(path, layers)
  return shown(resolved, resolved.value === undefined || resolved.value === null || resolved.value === '' ? unset : formatOverrideValue(resolved.value))
}

export interface DebugHttpRunConfiguration {
  version: string
  timeouts: string
  connections: string
  cookies: string
  tls: string
  proxy: string
}

/**
 * The HTTP cache state the run applies. A set browser_emulation simulate_cache
 * replaces http.cache_enabled in the engine, except that a session override of
 * http.cache_enabled (a partial row that does not list simulate_cache) also
 * rewrites simulate_cache on the backend.
 */
function httpCacheState(layers: DebugRunConfigurationLayers): string {
  const httpCache = resolveDebugRunValue('http.cache_enabled', layers)
  const simulate = resolveDebugRunValue('browser_emulation.cache.simulate_cache', layers)
  const simulateSet = typeof simulate.value === 'boolean'
  const resolved = simulateSet && (simulate.session || !httpCache.session) ? simulate : httpCache
  const value = resolved.value === undefined || resolved.value === null ? false : Boolean(resolved.value)
  return shown(resolved, value ? 'enabled' : 'disabled')
}

/** The HTTP rows of the Run configuration table. */
export function debugHttpRunConfiguration(layers: DebugRunConfigurationLayers): DebugHttpRunConfiguration {
  const maxTLS = resolveDebugRunValue('http.tls.max_version', layers)
  const insecure = resolveDebugRunValue('http.tls.insecure_skip_verify', layers)
  const proxyURL = resolveDebugRunValue('http.proxy.url', layers)
  return {
    version: plain('http.version', layers, 'auto (HTTP/1.1 + HTTP/2)'),
    timeouts: [
      named('http.request_timeout_ms', ms('http.request_timeout_ms', layers)),
      named('http.connect_timeout_ms', ms('http.connect_timeout_ms', layers)),
      named('http.tls_timeout_ms', ms('http.tls_timeout_ms', layers)),
    ].join(' · '),
    connections: [
      named('http.keep_alive', onOff('http.keep_alive', layers, 'on', 'off', true)),
      named('http.max_redirects', plain('http.max_redirects', layers, '10')),
      named('http.max_conns_per_host', plain('http.max_conns_per_host', layers, '100')),
    ].join(' · '),
    cookies: `${named('http.cookies_enabled', onOff('http.cookies_enabled', layers, 'on', 'off', true))}${resolveDebugRunValue('http.clear_cookies_per_iteration', layers).value ? ' (clear each iteration)' : ''} · ${named('http.cache_enabled', httpCacheState(layers))}`,
    tls: `${named('http.tls.min_version', plain('http.tls.min_version', layers, '1.2'))}${maxTLS.value ? ` · ${named('http.tls.max_version', shown(maxTLS, String(maxTLS.value)))}` : ''}${insecure.value ? ` · ${shown(insecure, runtimeConfigFieldLabel('http.tls.insecure_skip_verify') ?? 'Skip server certificate verification')}` : ''}`,
    // formatOverrideValue drops user:password from a proxy URL.
    proxy: `${proxyModeLabel(layers, proxyURL)}${proxyURL.value ? ` (${shown(proxyURL, formatOverrideValue(proxyURL.value))})` : ''}`,
  }
}

// The engine treats an unset proxy mode with a proxy URL as a custom proxy
// (applyProxy in pkg/protocol/http/config.go, dsl.HTTPProxyModeLabel).
function proxyModeLabel(layers: DebugRunConfigurationLayers, proxyURL: Resolved): string {
  const mode = resolveDebugRunValue('http.proxy_mode', layers)
  const set = normalizedProxyMode(mode.value)
  const unknown = unknownProxyMode(mode.value)
  const label = (value: string) => PROXY_MODE_OPTIONS.find(option => option.value === value)?.label ?? value
  if (unknown) return shown(mode, `Unknown (${unknown}), used as no proxy`)
  if (set) return shown(mode, label(set))
  const hasURL = typeof proxyURL.value === 'string' && proxyURL.value.trim() !== ''
  if (hasURL) return shown(mode, label('custom'))
  return layers.httpProxyModeDefault ? `${label(layers.httpProxyModeDefault)} (fleet default)` : 'Default'
}

/** The base URL a run of the session targets, or undefined when the session does not override it. */
export function debugSessionBaseURL(layers: DebugRunConfigurationLayers): string | undefined {
  const resolved = resolveDebugRunValue('base_url', layers)
  return resolved.session ? `${formatOverrideValue(resolved.value)}${SESSION_OVERRIDE_MARK}` : undefined
}

/** The target a debug run records in its history: the session base URL override, then the script's, both without credentials. */
export function debugRunTarget(session: DebugSessionOverrideDraft | undefined, script: ScriptConfig): string {
  const resolved = effectiveDebugValue('base_url', { session, script })
  if (resolved.provenance === 'session_override' && resolved.value) return formatOverrideValue(resolved.value)
  return script.base_url ? formatOverrideValue(script.base_url) : 'Action-specific targets'
}

/** Max retries, with the delay and backoff when retries are on. */
export function debugRetriesLabel(layers: DebugRunConfigurationLayers): string {
  const retries = resolveDebugRunValue('error_handling.max_retries', layers)
  const delay = resolveDebugRunValue('error_handling.retry_delay_ms', layers)
  const backoff = resolveDebugRunValue('error_handling.retry_backoff', layers)
  const count = Number(retries.value ?? 0) || 0
  const delayText = `${formatMillisecondsWithHint(Number(delay.value ?? ENGINE_RETRY_DELAY_MS))}${delay.zeroDefault ? ZERO_ENGINE_DEFAULT_MARK : ''}`
  const backoffLabel = RETRY_BACKOFF_OPTIONS.find(option => option.value === (backoff.value || 'fixed'))?.label ?? String(backoff.value)
  const detail = count ? ` (${delayText}, ${backoffLabel} backoff)` : ''
  return `${count}${detail}${retries.session || (count && (delay.session || backoff.session)) ? SESSION_OVERRIDE_MARK : ''}`
}

/** Pacing never schedules a single-VUser debug replay, whereas multi-VUser debug runs honor script and session pacing per VUser. */
export function debugPacingLabel(input: DebugRunConfigurationLayers | ScriptConfig, multiVUser = false): string {
  const layers: DebugRunConfigurationLayers = 'script' in input ? input : { script: input }
  if (multiVUser) {
    const session = sessionRuntimeOverrides(layers.session, true)
    const pacing = effectiveRuntimeSection<PacingConfig>('pacing', [session], layers.script.pacing)
    const label = formatPacingTiming(pacing) || 'None'
    return isFieldOverridden(session, 'pacing') ? `${label}${SESSION_OVERRIDE_MARK}` : label
  }
  const scripted = formatPacingTiming(layers.script.pacing)
  return scripted ? `${DEBUG_PACING_SKIPPED_LABEL} (script: ${scripted})` : DEBUG_PACING_SKIPPED_LABEL
}

/** "None", or how many session overrides the run applies (each is listed in its own row). */
export function debugSessionOverridesLabel(session?: DebugSessionOverrideDraft, multiVUser = false): string {
  const count = sessionOverridePaths(session, multiVUser).length
  if (count === 0) return 'None'
  return `${count} ${count === 1 ? 'setting' : 'settings'}`
}

/** The source a run's settings come from: the script or unsaved draft, plus the session overrides. */
export function debugRunSourceLabel(draft: boolean, session?: DebugSessionOverrideDraft, multiVUser = false): string {
  const base = draft ? 'Unsaved draft' : 'Script settings'
  const count = sessionOverridePaths(session, multiVUser).length
  return count ? `${base} + ${count} session ${count === 1 ? 'override' : 'overrides'}` : base
}

/** The think time a run applies: the script's, with the session's think-time overrides laid over it. */
export function debugThinkTimeLabel(layers: DebugRunConfigurationLayers, ignored: boolean): string {
  const session = sessionRuntimeOverrides(layers.session)
  const thinkTime = effectiveRuntimeSection<ThinkTimeConfig>('think_time', [session], layers.script.think_time)
  const label = effectiveThinkTimeLabel({ ...layers.script, think_time: thinkTime })
  const marked = isFieldOverridden(session, 'think_time') ? `${label}${SESSION_OVERRIDE_MARK}` : label
  return ignored ? `Ignored for debug (${marked})` : marked
}

/**
 * The configuration block a run comparison shows. sessionOverridePaths names
 * the runtime paths the session overrode (header names included), never their
 * values: a session credential may be a literal.
 */
export function debugRunConfiguration(record: Omit<DebugRunRecord, 'report'> | null | undefined, report: BrowserReplayReport) {
  return { target: record?.target, failurePolicy: record?.failurePolicy, capture: record?.options.capture, ignoreThinkTime: record?.options.ignoreThinkTime, networkTrace: record ? record.options.networkTrace !== false : undefined, iterations: record ? record.iterations ?? 1 : undefined, sessionOverridePaths: record ? sessionOverridePaths(record.options.runtimeOverrides, Boolean(record.concurrency)) : undefined, inputs: record?.inputs, runtime: report.runtime_profile }
}
