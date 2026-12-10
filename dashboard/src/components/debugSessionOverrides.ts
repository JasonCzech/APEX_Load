import type { ScenarioRuntimeSettingsDraft } from '../types'
import type { PartialRuntimeSettingsOverride } from '../types/runtimeSettings'
import type { ScriptConfig, ScriptDefinition } from '../types/scripts'
import { captureScript, type DebugCapture } from './debuggerExperience'
import type { RuntimeValueProvenance } from './runtime-settings/canonicalRuntimeTaxonomy'
import {
  effectiveRuntimeValue,
  normalizeRuntimeOverrideFieldPath,
  overrideFieldValue,
  partialRuntimeOverrideFromDraft,
  resetOverrideField,
  runtimeOverrideFieldPaths,
  runtimeOverridePathWireSegments,
  sameRuntimeValue,
  setOverrideField,
  writeConfigSegments,
} from './runtimeSettingsModel'

// Debugger session runtime overrides: a partial RuntimeSettingsOverride
// (override_fields) the debugger sends as runtime_overrides on the two
// debug-session starts, POST /api/v1/scripts/{id}/debug/sessions and
// /scripts/debug/sessions, and on native browser replay. (The server also
// accepts runtime_overrides on /scripts/{id}/replay and /scripts/replay; the
// dashboard does not send it there.) The server applies it to a clone of the
// script after the trusted-import and Java VUser approval checks
// (pkg/api/handlers_replay.go applyReplayOrDebugRuntimeOverrides), so it never
// changes script.config and never dirties the script.
//
// Precedence, highest first (pkg/api/handlers_script_debug.go
// applyScriptDebugOverrides):
//   1. Debug options: Ignore think time, After a failure and the Run N
//      iterations mode. They are explicit request fields, which the server
//      applies after runtime_overrides, so they always win. The debugger's
//      Log level option is not a runtime setting: it filters the debugger log
//      and never sets the script's VUser log level (log.level), which a
//      session override may set.
//   2. Session runtime overrides (this module).
//   3. The script's runtime settings (the unsaved draft when it has edits).
//   4. Engine defaults (GET /api/v1/dsl/config-defaults).
// The paths Debug options own are never offered or sent as session overrides,
// so one setting has one control.

/** A session override draft: the shared partial draft (always with override_fields). */
export type DebugSessionOverrideDraft = ScenarioRuntimeSettingsDraft

/** Paths a Debug option owns, with the option that sets them. */
export const DEBUG_OPTION_OWNED_PATHS: Readonly<Record<string, string>> = {
  'think_time.ignore': 'Ignore think time',
  'error_handling.continue_on_error': 'After a failure',
  'run_logic.iterations': 'Run mode (iterations)',
}

/** Sections a single-VUser debug replay does not schedule. */
const DEBUG_SKIPPED_SECTIONS = ['pacing'] as const

export const DEBUG_SESSION_PRECEDENCE = 'Debug options win over session overrides, which win over the script’s runtime settings, which win over engine defaults.'

export const DEBUG_PACING_SKIPPED_LABEL = 'Skipped in single-VUser debug replay'

export const DEBUG_MULTI_VUSER_PACING_LABEL = 'Script pacing applies in multi-VUser debug runs'

function canonical(path: string): string {
  return normalizeRuntimeOverrideFieldPath(path) ?? path
}

/** Whether a session override may carry `path` (Debug options and skipped sections never, unless multi-VUser enables pacing). */
export function isDebugSessionOverridablePath(path: string, multiVUser = false): boolean {
  const normalized = canonical(path)
  if (Object.prototype.hasOwnProperty.call(DEBUG_OPTION_OWNED_PATHS, normalized)) return false
  // A listed ancestor of an owned path (a whole `think_time`, `error_handling` or
  // `run_logic` section) would set it too.
  if (Object.keys(DEBUG_OPTION_OWNED_PATHS).some(owned => owned.startsWith(`${normalized}.`))) return false
  if (multiVUser) return true
  return !DEBUG_SKIPPED_SECTIONS.some(section => normalized === section || normalized.startsWith(`${section}.`))
}

/** The paths the session overrides, in edit order. */
export function sessionOverridePaths(draft?: DebugSessionOverrideDraft, multiVUser = false): string[] {
  return runtimeOverrideFieldPaths(draft).filter(path => isDebugSessionOverridablePath(path, multiVUser))
}

export function sessionOverrideCount(draft?: DebugSessionOverrideDraft, multiVUser = false): number {
  return sessionOverridePaths(draft, multiVUser).length
}

function normalizeDraft(draft: DebugSessionOverrideDraft): DebugSessionOverrideDraft | undefined {
  return runtimeOverrideFieldPaths(draft).length > 0 ? draft : undefined
}

/** Overrides one path for this session; a path a Debug option owns is refused. */
export function setSessionOverride(draft: DebugSessionOverrideDraft | undefined, path: string, value: unknown, multiVUser = false): DebugSessionOverrideDraft | undefined {
  if (!isDebugSessionOverridablePath(path, multiVUser)) return draft
  return normalizeDraft(setOverrideField(draft, path, value))
}

/** Returns one path to the script's value; an empty draft becomes undefined. */
export function resetSessionOverride(draft: DebugSessionOverrideDraft | undefined, path: string): DebugSessionOverrideDraft | undefined {
  if (!draft) return undefined
  return normalizeDraft(resetOverrideField(draft, path))
}

/** Returns true when a session override draft explicitly sets or lists any `pacing.*` field. */
export function hasPacingSessionOverride(draft?: DebugSessionOverrideDraft): boolean {
  return Boolean(draft && (draft.pacing || runtimeOverrideFieldPaths(draft).some(path => path === 'pacing' || path.startsWith('pacing.'))))
}

/** The value the session sets at `path`, or undefined when it inherits. */
export function sessionOverrideValue(draft: DebugSessionOverrideDraft | undefined, path: string, multiVUser = false): unknown {
  return isDebugSessionOverridablePath(path, multiVUser) ? overrideFieldValue(draft, path) : undefined
}

export function isSessionOverridden(draft: DebugSessionOverrideDraft | undefined, path: string, multiVUser = false): boolean {
  const normalized = canonical(path)
  return sessionOverridePaths(draft, multiVUser).some(field => field === normalized || normalized.startsWith(`${field}.`))
}

/** Each overridden path keyed to 'session_override', for the canonical group rail. */
export function sessionOverrideProvenance(draft?: DebugSessionOverrideDraft, multiVUser = false): Record<string, RuntimeValueProvenance> {
  return Object.fromEntries(sessionOverridePaths(draft, multiVUser).map(path => [path, 'session_override' as const]))
}

export interface DebugValueLayers {
  session?: DebugSessionOverrideDraft
  script?: ScriptConfig
  engine?: ScriptConfig
}

/**
 * The User-Agent the script's browser emulation sends instead of
 * http.user_agent, or undefined when emulation leaves it alone. The engine
 * applies config.browser_emulation after the HTTP settings and after the
 * session overrides (pkg/engine/config_protocols.go
 * appendBrowserEmulationHTTPConfig): a specific browser, or a custom mode with
 * a custom User-Agent, owns the header, so a session http.user_agent is never
 * sent.
 */
export function browserEmulationUserAgent(config?: ScriptConfig): { value: string; note: string } | undefined {
  const emulation = config?.browser_emulation
  if (!emulation) return undefined
  const mode = String(emulation.mode || '').trim().toLowerCase()
  if (mode === 'custom') {
    const custom = String(emulation.custom_user_agent || '').trim()
    return custom ? { value: custom, note: 'Browser emulation (custom User-Agent) sets the User-Agent, so a session override here is not sent. Change browser emulation in Runtime settings.' } : undefined
  }
  if (mode === 'specific') {
    const browser = [emulation.browser_type, emulation.browser_version].map(part => String(part || '').trim()).filter(Boolean).join(' ')
    const platform = String(emulation.platform || '').trim()
    const described = `Emulated browser${browser || platform ? ` (${[browser, platform].filter(Boolean).join(', ')})` : ''}`
    return { value: described, note: 'Browser emulation sends the emulated browser’s User-Agent, so a session override here is not sent. Change browser emulation in Runtime settings.' }
  }
  return undefined
}

/** One path resolved session override → script → engine default, with where it came from. */
export function effectiveDebugValue(path: string, layers: DebugValueLayers, multiVUser = false): { value: unknown; provenance: RuntimeValueProvenance } {
  if (canonical(path) === 'http.user_agent') {
    const emulated = browserEmulationUserAgent(layers.script)
    if (emulated) return { value: emulated.value, provenance: 'script' }
  }
  const session = layers.session && sessionOverridePaths(layers.session, multiVUser).length > 0 ? layers.session : undefined
  const resolved = effectiveRuntimeValue(path, { group: isDebugSessionOverridablePath(path, multiVUser) ? session : undefined, script: layers.script, engine: layers.engine })
  return { value: resolved.value, provenance: resolved.provenance === 'group_override' ? 'session_override' : resolved.provenance }
}

/** What the script (then the engine) supplies at `path`, ignoring the session. */
export function inheritedDebugValue(path: string, layers: DebugValueLayers): { value: unknown; provenance: RuntimeValueProvenance } {
  return effectiveDebugValue(path, { script: layers.script, engine: layers.engine })
}

/**
 * The wire row (override_fields listed) the session sends as runtime_overrides,
 * or undefined when it overrides nothing. Owned and skipped paths are dropped.
 */
export function sessionRuntimeOverrides(draft?: DebugSessionOverrideDraft, multiVUser = false): PartialRuntimeSettingsOverride | undefined {
  const paths = sessionOverridePaths(draft, multiVUser)
  if (paths.length === 0) return undefined
  const clean = paths.reduce<DebugSessionOverrideDraft | undefined>((next, path) => setOverrideField(next, path, overrideFieldValue(draft, path)), undefined)
  return partialRuntimeOverrideFromDraft(clean)
}

/**
 * The debugger's evidence capture, as the override leaves captureScript would
 * write into a draft body: successful message detail and the advanced network
 * trace. A stored script runs without a body, so these travel as overrides.
 */
export function captureOverrideEntries(script: ScriptDefinition, capture: DebugCapture | undefined, networkTrace: boolean): Array<[string, unknown]> {
  const captured = captureScript(script, capture || 'diagnostic', networkTrace)
  if (captured === script) return []
  const entries: Array<[string, unknown]> = []
  if (!sameRuntimeValue(captured.config.log?.extended_options, script.config.log?.extended_options)) {
    entries.push(['log.extended_options', captured.config.log?.extended_options ?? []])
  }
  if (!sameRuntimeValue(captured.config.results?.message_detail, script.config.results?.message_detail)) {
    entries.push(['results.message_detail', captured.config.results?.message_detail])
  }
  return entries
}

export interface StoredSessionRequestContext {
  /** The editor's current script (the stored projection when it has no edits). */
  script: ScriptDefinition
  /** The editor has unsaved edits, so the request sends the draft body. */
  unsavedEdits: boolean
  /**
   * The stored content revision the editor shows. A body-less start names it so
   * the server refuses (409) rather than run a newer stored revision than the
   * one the editor's outline, breakpoints and evidence describe. Without it the
   * request keeps the body.
   */
  baselineRevision?: string | null
  capture?: DebugCapture
  networkTrace: boolean
  overrides?: DebugSessionOverrideDraft
  multiVUser?: boolean
}

type SessionRequestBody<T> = Omit<T, 'script' | 'runtime_overrides'> & {
  script?: ScriptDefinition
  runtime_overrides?: PartialRuntimeSettingsOverride
  expected_content_revision?: string
}

/**
 * Whether a stored script's debug-session start sends the script body: it has
 * unsaved edits, or no baseline revision to pin a body-less start to. The
 * session overrides panel names the run's source from this, so it never says
 * the body is not sent when storedSessionRequestBody sends it.
 */
export function storedSessionSendsScriptBody(context: { unsavedEdits: boolean; baselineRevision?: string | null }): boolean {
  return context.unsavedEdits || !context.baselineRevision?.trim()
}

/**
 * The body for a stored script's debug-session start. With no unsaved edits
 * and a known baseline revision it sends no script: the server runs its own
 * stored script at that revision (keeping a credential-preserving import's
 * trust and the Java VUser approval), with the debugger capture and the
 * session overrides as runtime_overrides, and refuses a newer revision. With
 * unsaved edits, or no baseline revision to pin, it keeps the body (already
 * captured) and adds the session overrides, which the server applies on top.
 */
export function storedSessionRequestBody<T extends { script?: ScriptDefinition }>(payload: T, context: StoredSessionRequestContext): SessionRequestBody<T> {
  const { script: body, ...copy } = { ...payload } as T & { runtime_overrides?: unknown }
  delete copy.runtime_overrides
  const rest = copy as Omit<T, 'script' | 'runtime_overrides'>
  const baselineRevision = context.baselineRevision?.trim()
  if (storedSessionSendsScriptBody(context) || !baselineRevision) {
    const runtimeOverrides = sessionRuntimeOverrides(context.overrides, Boolean(context.multiVUser))
    return { ...rest, ...(body ? { script: body } : {}), ...(runtimeOverrides ? { runtime_overrides: runtimeOverrides } : {}) }
  }
  let merged: DebugSessionOverrideDraft | undefined
  for (const [path, value] of captureOverrideEntries(context.script, context.capture, context.networkTrace)) {
    merged = setOverrideField(merged, path, value)
  }
  for (const path of sessionOverridePaths(context.overrides, Boolean(context.multiVUser))) {
    merged = setOverrideField(merged, path, overrideFieldValue(context.overrides, path))
  }
  const runtimeOverrides = merged && runtimeOverrideFieldPaths(merged).length > 0 ? partialRuntimeOverrideFromDraft(merged) : undefined
  return { ...rest, expected_content_revision: baselineRevision, ...(runtimeOverrides ? { runtime_overrides: runtimeOverrides } : {}) }
}

/**
 * The body for a draft (unsaved, no script id) debug-session start: the draft plus the session overrides.
 * Native browser replay uses it on both routes, since its stored route always runs the editor's copy.
 */
export function draftSessionRequestBody<T extends { script: ScriptDefinition }>(payload: T, overrides?: DebugSessionOverrideDraft, multiVUser = false): T & { runtime_overrides?: PartialRuntimeSettingsOverride } {
  const runtimeOverrides = sessionRuntimeOverrides(overrides, multiVUser)
  const next = { ...payload } as T & { runtime_overrides?: PartialRuntimeSettingsOverride }
  delete next.runtime_overrides
  if (runtimeOverrides) next.runtime_overrides = runtimeOverrides
  return next
}

type DefaultHeaderEntry = { name: string; value: string; enabled?: boolean }

function sameHeaderName(left: string, right: string): boolean {
  return left.trim().toLowerCase() === right.trim().toLowerCase()
}

function httpSection(config: Record<string, unknown>): Record<string, unknown> {
  const current = config.http
  if (current === null || typeof current !== 'object' || Array.isArray(current)) config.http = {}
  return config.http as Record<string, unknown>
}

function headerList(http: Record<string, unknown>): DefaultHeaderEntry[] {
  return Array.isArray(http.default_header_list) ? (http.default_header_list as DefaultHeaderEntry[]) : []
}

function removeDefaultHeaderMapCopies(http: Record<string, unknown>, name: string, keep?: string) {
  const map = http.default_headers
  if (map === null || typeof map !== 'object' || Array.isArray(map)) return
  const record = map as Record<string, unknown>
  for (const key of Object.keys(record)) {
    if (key !== keep && sameHeaderName(key, name)) delete record[key]
  }
  if (Object.keys(record).length === 0) delete http.default_headers
}

function removeDefaultHeaderCopies(config: Record<string, unknown>, name: string) {
  const http = httpSection(config)
  const list = headerList(http).filter(entry => !sameHeaderName(entry.name, name))
  if (list.length > 0) http.default_header_list = list
  else delete http.default_header_list
  removeDefaultHeaderMapCopies(http, name)
}

/**
 * Promotes one session header the way the controller applies it: the ordered
 * default_header_list shadows the legacy map at run time (and the Request
 * defaults editor keeps only the list), so a script with a list gets the value
 * in its list, rewritten in place or appended; a map-only script keeps one map
 * key for the name, whatever its case. No value removes the header.
 */
function promoteDefaultHeader(config: Record<string, unknown>, name: string, value: unknown) {
  if (!name.trim()) return
  if (value === undefined) {
    removeDefaultHeaderCopies(config, name)
    return
  }
  const text = String(value)
  const http = httpSection(config)
  const list = headerList(http)
  if (list.length > 0) {
    let rewritten = false
    const next: DefaultHeaderEntry[] = []
    for (const entry of list) {
      if (!sameHeaderName(entry.name, name)) next.push(entry)
      else if (!rewritten) {
        rewritten = true
        next.push({ name: entry.name, value: text })
      }
    }
    if (!rewritten) next.push({ name, value: text })
    http.default_header_list = next
    removeDefaultHeaderMapCopies(http, name)
    return
  }
  removeDefaultHeaderMapCopies(http, name, name)
  const map = http.default_headers
  http.default_headers = { ...(map && typeof map === 'object' && !Array.isArray(map) ? map as Record<string, unknown> : {}), [name]: text }
}

/** The script's own default value for a header (the enabled ordered entry first, then the legacy map), matched case-insensitively. */
export function scriptDefaultHeaderValue(config: ScriptConfig | undefined, name: string): string | undefined {
  const http = (config as unknown as { http?: Record<string, unknown> } | undefined)?.http
  if (!http) return undefined
  const listed = headerList(http).find(entry => sameHeaderName(entry.name, name) && entry.enabled !== false)
  if (listed) return listed.value
  if (headerList(http).some(entry => sameHeaderName(entry.name, name))) return undefined
  const map = http.default_headers
  if (!map || typeof map !== 'object' || Array.isArray(map)) return undefined
  const key = Object.keys(map).find(candidate => sameHeaderName(candidate, name))
  return key === undefined ? undefined : String((map as Record<string, unknown>)[key])
}

/**
 * Writes the session overrides into a script config, as the Author runtime
 * settings editor would: each overridden path takes the session's value (an
 * explicit empty override removes the script's value). Paths outside
 * ScriptConfig (env, Java Env, redaction rules) cannot be promoted and are
 * returned in `skipped`.
 */
export function promoteSessionOverrides(config: ScriptConfig, draft?: DebugSessionOverrideDraft, multiVUser = false): { config: ScriptConfig; promoted: string[]; skipped: string[] } {
  const next = structuredClone(config) as unknown as Record<string, unknown>
  const promoted: string[] = []
  const skipped: string[] = []
  for (const path of sessionOverridePaths(draft, multiVUser)) {
    const wire = runtimeOverridePathWireSegments(path)
    if (!wire || wire[0] === 'env' || wire[0] === 'java_vuser' || wire[0] === 'redaction_rules') {
      skipped.push(path)
      continue
    }
    const segments = wire[0] === 'browser_config' ? ['browser', ...wire.slice(1)] : wire
    const value = overrideFieldValue(draft, path)
    if (segments[0] === 'http' && segments[1] === 'default_headers' && segments.length > 2) {
      promoteDefaultHeader(next, segments.slice(2).join('.'), value)
    } else {
      writeConfigSegments(next, segments, value)
      if (segments.length === 2 && segments[0] === 'http' && segments[1] === 'user_agent' && typeof value === 'string' && value.trim() !== '') {
        // The typed user agent only applies when no default header carries
        // User-Agent, so promoting it drops those copies.
        removeDefaultHeaderCopies(next, 'User-Agent')
      }
    }
    promoted.push(path)
  }
  return { config: next as unknown as ScriptConfig, promoted, skipped }
}
