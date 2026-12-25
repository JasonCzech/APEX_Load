// Shared, framework-agnostic model for Browser/Script runtime overrides.
//
// These pure helpers back both the Script Editor-style summary formatting and the
// Scenario builder's per-group runtime editor: they format an override field for
// display, resolve which layer an effective value comes from (group override →
// scenario default → script default), and mirror the backend's field-to-protocol
// applicability rule (see pkg/api fieldApplicableForProtocol).

import { type RuntimeBrowserSettings, type RuntimeJavaVuserSettings, type RuntimeSettingsOverride, type ScenarioRuntimeSettingsDraft } from '../types'
import { type PartialRuntimeSettingsOverride, type RuntimeProtocolOverrideSections, type RuntimeProtocolSectionKey } from '../types/runtimeSettings'
import { type BrowserConfig, type BrowserEmulationConfig, type ErrorHandlingConfig, type HTTPConfig, type LogConfig, type PacingConfig, type RunLogicConfig, type ScriptConfig, type ScriptResultsConfig, type SOAPConfig, type ThinkTimeConfig, type TransactionSLAConfig, type WebRuntimeConfig, type WebSocketConfig } from '../types/scripts'
import { runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import { formatBrowserRuntimeSummary } from './browserRuntimeSummary'
import { formatHTTPVersion } from './httpVersionModel'
import { formatMillisecondsRangeWithHint, formatMillisecondsWithHint, formatPacingTiming, formatRuntimeUnitValue, formatThinkTimeMean } from './runtimeTiming'
import { AUTO_TRANSACTIONS_OPTIONS, BLOCK_SCHEDULING_OPTIONS, LOG_LEVEL_OPTIONS, RETRY_BACKOFF_OPTIONS, WORKLOAD_MODEL_OPTIONS } from './runtime-settings/scenarioOverrideOptions'
import { effectiveThinkTimeMode } from './thinkTimeConfig'
import { RUNTIME_VALUE_PROVENANCE_LABELS } from './runtime-settings/runtimeValueProvenance'
import RUNTIME_OVERRIDE_BLOCK_ZERO_LEAVES from './runtimeOverrideBlockZeroLeaves.json'
import RUNTIME_OVERRIDE_ZERO_LEAVES from './runtimeOverrideZeroLeaves.json'

export { formatBrowserRuntimeSummary }
export { formatHTTPVersion, HTTP_VERSION_OPTIONS } from './httpVersionModel'

/** The layer an effective runtime value resolves to, most specific first. */
export type RuntimeFieldSource = 'group' | 'scenario' | 'mixed' | 'script' | 'engine'

/** The field badges' words (RUNTIME_VALUE_PROVENANCE_LABELS), so a Summary row and a field name one layer the same way. */
export const RUNTIME_FIELD_SOURCE_LABEL: Record<RuntimeFieldSource, string> = {
  group: RUNTIME_VALUE_PROVENANCE_LABELS.group_override,
  scenario: RUNTIME_VALUE_PROVENANCE_LABELS.scenario_default,
  // A partial row lists only some fields of the section; the rest are inherited.
  mixed: 'Partly overridden',
  script: RUNTIME_VALUE_PROVENANCE_LABELS.script,
  engine: RUNTIME_VALUE_PROVENANCE_LABELS.engine_default,
}

/**
 * Descriptive labels for fields whose engine default is a behavior rather than a
 * concrete value (or whose false/zero default is dropped by JSON omitempty), so the
 * effective-value display always reads as a real value — never a blank placeholder.
 */
const ENGINE_FALLBACK_LABEL: Partial<Record<RuntimeFieldKey, string>> = {
  iterations: 'Duration-driven',
  // error_handling has no fallback label: its row always states continue-on-error,
  // resolved by resolveSummaryContinueOnError (enabled unless a layer disables it).
  web_runtime: 'None',
  think_time: 'None',
  pacing: 'None',
  browser_emulation: 'None',
}

/** Override fields the scenario builder can manage per group (Phase 1 surface). */
export type RuntimeFieldKey =
  | 'results'
  | 'iterations'
  | 'pacing'
  | 'think_time'
  | 'browser'
  | 'log_level'
  | 'auto_transactions'
  | 'error_handling'
  | 'log'
  | 'run_logic'
  | 'http'
  | 'websocket'
  | 'web_runtime'
  | 'browser_config'
  | 'browser_emulation'
  | 'java_vuser'

function isPresent(value: unknown): boolean {
  return value !== undefined && value !== null && value !== ''
}

/**
 * resolveRuntimeFieldSource returns which layer supplies the effective value for a
 * field: the group override if present, else the scenario default, else the script
 * default. `hasGroupOverride` lets the editor show a clear/revert affordance.
 */
export function resolveRuntimeFieldSource(
  groupValue: unknown,
  scenarioValue: unknown,
): { source: RuntimeFieldSource; hasGroupOverride: boolean } {
  if (isPresent(groupValue)) return { source: 'group', hasGroupOverride: true }
  if (isPresent(scenarioValue)) return { source: 'scenario', hasGroupOverride: false }
  return { source: 'script', hasGroupOverride: false }
}

export function formatPacing(pacing?: RuntimeSettingsOverride['pacing']): string | null {
  return formatPacingTiming(pacing)
}

/** Leaves a think time section with no type can still carry, in the order the editor shows them. */
const UNTYPED_THINK_TIME_LEAVES = ['mean_ms', 'std_ms', 'min_ms', 'max_ms', 'min_percent', 'max_percent', 'multiplier', 'limit_ms'] as const

/**
 * A section the engine samples no delay for. With an explicit type (none, or
 * one the engine does not sample) or no values it reads None; a section with
 * no type that still carries values names them, so a mean or bounds set
 * without a type are not hidden.
 */
function formatUntypedThinkTime(thinkTime: ThinkTimeConfig): string {
  if (thinkTime.type?.trim()) return 'None'
  const leaves = UNTYPED_THINK_TIME_LEAVES.flatMap(key => {
    const value = thinkTime[key]
    if (typeof value !== 'number' || !Number.isFinite(value)) return []
    const field = runtimeConfigField(`think_time.${key}`)
    const label = field?.short_label || field?.label || key.replace(/_/g, ' ')
    return [`${label} ${formatRuntimeUnitValue(value, field?.unit)}`]
  })
  return leaves.length ? `None (no type set) · ${leaves.join(', ')}` : 'None'
}

export function formatThinkTime(thinkTime?: RuntimeSettingsOverride['think_time']): string | null {
  if (!thinkTime) return null
  if (thinkTime.ignore) return 'Disabled'
  // The mode the engine samples: an exponential distribution wins over the type.
  const mode = effectiveThinkTimeMode(thinkTime)
  if (mode === 'none') return formatUntypedThinkTime(thinkTime)
  if (mode === 'random_percentage') return `${thinkTime.min_percent ?? 0}–${thinkTime.max_percent ?? 0}% of recorded think time`
  if (mode === 'recorded') return 'Replay recorded think time'
  if (mode === 'uniform') return `Uniform · ${formatMillisecondsRangeWithHint(thinkTime.min_ms ?? 0, thinkTime.max_ms ?? 0)}`
  // An exponential draw with no mean takes the midpoint of its bounds (computeThinkTime).
  const mean = mode === 'exponential' && !(thinkTime.mean_ms && thinkTime.mean_ms > 0) && ((thinkTime.min_ms ?? 0) > 0 || (thinkTime.max_ms ?? 0) > 0)
    ? ((thinkTime.min_ms ?? 0) + (thinkTime.max_ms ?? 0)) / 2
    : thinkTime.mean_ms || 0
  return formatThinkTimeMean(mode, mean)
}

/** A select value as its editor names it, else the raw value in words. */
function optionLabel(options: readonly { value: string; label: string }[], value: string): string {
  return options.find(option => option.value === value)?.label ?? value.replace(/_/g, ' ')
}

/**
 * The scenario review line for a pacing or think time section: the layer-0
 * row's value when that row sets the section, else the inherited wording. A
 * partial row that leaves the type to the script reads as the script's
 * setting with overridden fields, never as "None".
 */
export function formatReviewTiming(
  section: 'pacing' | 'think_time',
  layers: Array<ScenarioRuntimeSettingsDraft | undefined>,
  inherits: string,
): string {
  const source = runtimeSectionSource(section, layers)
  if (source?.layer !== 0) return inherits
  const value = effectiveRuntimeSection<unknown>(section, layers)
  const scriptFallback = section === 'pacing' ? 'script pacing with overridden fields' : 'script think time with overridden fields'
  if (section === 'think_time' && !source.whole) {
    const thinkTime = value as RuntimeSettingsOverride['think_time']
    if (thinkTime && !thinkTime.type && !thinkTime.ignore && thinkTime.distribution !== 'exponential') return scriptFallback
  }
  const text = section === 'pacing'
    ? formatPacing(value as RuntimeSettingsOverride['pacing'])
    : formatThinkTime(value as RuntimeSettingsOverride['think_time'])
  if (text) return text
  if (source.whole) return inherits
  return scriptFallback
}

export function formatLogLevel(level?: string): string | null {
  return level ? optionLabel(LOG_LEVEL_OPTIONS, level) : null
}

export function formatAutoTransactions(value?: string): string | null {
  if (!value) return null
  return optionLabel(AUTO_TRANSACTIONS_OPTIONS, value)
}

export function formatIterations(iterations?: number): string | null {
  return iterations === undefined || iterations === null ? null : `${iterations}`
}

/** Milliseconds with a seconds hint, as the editors show durations: "45000 ms (45 s)". */
function formatSummaryMilliseconds(value: number): string {
  return formatMillisecondsWithHint(value)
}

/** The editor's option label for a retry backoff; an unknown value reads in sentence case. */
function formatRetryBackoff(value: string): string {
  const option = RETRY_BACKOFF_OPTIONS.find(item => item.value === value)
  if (option) return option.label
  const text = value.replace(/_/g, ' ')
  return text.charAt(0).toUpperCase() + text.slice(1)
}

export function formatErrorHandling(errorHandling?: RuntimeSettingsOverride['error_handling']): string | null {
  if (!errorHandling) return null
  const parts: string[] = []
  if (errorHandling.continue_on_error !== undefined) {
    parts.push(errorHandling.continue_on_error ? 'Continue on error' : 'Stop on error')
  }
  if (errorHandling.fail_transaction_on_error_message !== undefined) {
    parts.push(errorHandling.fail_transaction_on_error_message ? 'Fail transaction on error message' : 'Error messages do not fail the transaction')
  }
  if (errorHandling.snapshot_on_error !== undefined) {
    parts.push(errorHandling.snapshot_on_error ? 'Snapshot on error' : 'No snapshot')
  }
  // An explicit 0 is a setting (no retries), not an absent one.
  if (typeof errorHandling.max_retries === 'number') {
    parts.push(errorHandling.max_retries === 0 ? 'No retries' : `${errorHandling.max_retries} ${errorHandling.max_retries === 1 ? 'retry' : 'retries'}`)
  }
  if (typeof errorHandling.retry_delay_ms === 'number') {
    parts.push(`Retry delay ${formatSummaryMilliseconds(errorHandling.retry_delay_ms)}`)
  }
  if (errorHandling.retry_backoff) parts.push(`${formatRetryBackoff(errorHandling.retry_backoff)} backoff`)
  if (errorHandling.retry_on?.length) parts.push(`Retry on ${errorHandling.retry_on.join(', ')}`)
  if (errorHandling.honor_retry_after !== undefined) {
    parts.push(errorHandling.honor_retry_after
      ? `Honor Retry-After${typeof errorHandling.retry_after_max_ms === 'number' ? `, capped at ${formatSummaryMilliseconds(errorHandling.retry_after_max_ms)}` : ''}`
      : 'Ignore Retry-After')
  } else if (typeof errorHandling.retry_after_max_ms === 'number') {
    parts.push(`Retry-After cap ${formatSummaryMilliseconds(errorHandling.retry_after_max_ms)}`)
  }
  return parts.length > 0 ? parts.join(' · ') : null
}

const WEBSOCKET_SUMMARY_LEAVES: ReadonlyArray<[keyof WebSocketConfig, string, 'ms' | 'bytes' | 'text' | 'bool']> = [
  ['callback_interval_ms', 'Callbacks', 'ms'],
  ['read_timeout_ms', 'Read timeout', 'ms'],
  ['write_timeout_ms', 'Write timeout', 'ms'],
  ['max_message_size', 'Max message', 'bytes'],
  ['origin', 'Origin', 'text'],
  ['subprotocol', 'Subprotocol', 'text'],
  ['compression', 'Compression', 'bool'],
  ['reconnect', 'Reconnect', 'bool'],
]

/** Every WebSocket leaf a section sets; a section with none reads as the default callback interval. */
export function formatWebSocket(websocket?: WebSocketConfig): string | null {
  if (!websocket) return null
  const record = websocket as unknown as Record<string, unknown>
  const parts: string[] = []
  for (const [key, label, kind] of WEBSOCKET_SUMMARY_LEAVES) {
    const value = record[key]
    if (value === undefined || value === null || value === '') continue
    if (kind === 'ms' && typeof value === 'number') parts.push(`${label} ${formatSummaryMilliseconds(value)}`)
    else if (kind === 'bytes' && typeof value === 'number') parts.push(`${label} ${value} bytes`)
    else if (kind === 'bool') parts.push(`${label} ${value ? 'on' : 'off'}`)
    else if (typeof value === 'object') parts.push(`${label} ${JSON.stringify(value)}`)
    else parts.push(`${label} ${String(value)}`)
  }
  return parts.length > 0 ? parts.join(' · ') : 'Callbacks 500 ms'
}

/**
 * The review sentence's error-handling text for override rows ordered highest
 * first: what they set, or that the script's section applies when none lists it.
 */
export function formatReviewErrorHandling(layers: ReadonlyArray<ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride | undefined>): string {
  if (!runtimeSectionSource('error_handling', layers)) return 'inherits script'
  return formatErrorHandling(effectiveRuntimeSection<RuntimeSettingsOverride['error_handling']>('error_handling', layers)) || 'overridden, with the engine defaults'
}

/** formatBrowserSummary is an alias for the shared browser-runtime formatter. */
export function formatBrowserSummary(browser?: RuntimeBrowserSettings): string | null {
  return formatBrowserRuntimeSummary(browser)
}

export function formatJavaVuserSummary(java?: RuntimeJavaVuserSettings): string | null {
  if (!java) return null
  const parts: string[] = []
  if (java.jdk_selection) parts.push(java.jdk_selection === 'specified' ? 'Specified JDK' : 'Internal JDK')
  if (java.additional_vm_parameters?.length) parts.push(`${java.additional_vm_parameters.length} VM param${java.additional_vm_parameters.length === 1 ? '' : 's'}`)
  if (java.classpath?.length) parts.push(`${java.classpath.length} classpath`)
  // Render the tri-state toggles when explicitly set (including false), so an
  // override whose only content is a false boolean still formats to a non-null
  // string. Otherwise formatEffectiveRuntimeField would treat the layer as empty
  // and mis-attribute the effective value to the script default.
  if (java.dedicated_class_loader !== undefined) parts.push(java.dedicated_class_loader ? 'dedicated loader' : 'no dedicated loader')
  if (java.skip_parameter_evaluation !== undefined) parts.push(java.skip_parameter_evaluation ? 'skip param eval' : 'no skip param eval')
  if (java.use_xbootclasspath !== undefined) parts.push(java.use_xbootclasspath ? 'xboot' : 'no xboot')
  if (java.jvm_sharing) {
    const perJVM = java.vusers_per_jvm ? ` (${java.vusers_per_jvm} per JVM)` : ''
    parts.push(java.jvm_sharing === 'shared'
      ? `shared JVMs${perJVM}`
      : java.jvm_sharing === 'threads'
        ? `LoadRunner threads${perJVM}`
        : 'one JVM per VUser')
  }
  return parts.length > 0 ? parts.join(' · ') : null
}

/**
 * isRuntimeFieldApplicable mirrors the backend fieldApplicableForProtocol (Phase 1):
 * browser device/runtime settings apply only to the browser protocol; every other
 * field is universal. The scenario builder uses this to render "Not applicable" rows
 * and to gate apply-to-groups against a destination group's protocol.
 */
function isHTTPProtocol(protocol?: string): boolean {
  if (isHTTPFamilyProtocol(protocol)) return true
  switch ((protocol || '').trim().toLowerCase()) {
    case 'https':
    case 'web_http':
    case 'web':
      return true
    default:
      return false
  }
}

/**
 * Exchange capture (results.message_detail) records HTTP-family exchanges; the
 * engine refuses sampled and adaptive capture for any other protocol, the
 * legacy https, web and web_http spellings included. Read from the catalog
 * row's protocols, as dsl.MessageDetailCaptureSupported (which the backend
 * fieldApplicableForProtocol("results.message_detail") and the engine call) is.
 */
export function isExchangeCaptureApplicable(protocol?: string): boolean {
  const protocols = runtimeConfigField('config.results.message_detail.mode')?.protocols ?? []
  return protocols.includes(runtimeProtocolFamily(protocol))
}

// config.base_url's catalog protocols (pkg/dsl protoBaseURL), by protocol
// family: the adapters that target it. Messaging, database, network, Appium
// and Java VUser scripts have none, and the server drops a base URL override
// for them (fieldApplicableForProtocol("base_url")).
const BASE_URL_PROTOCOLS: ReadonlySet<string> = new Set((runtimeConfigField('config.base_url')?.protocols ?? []).map(protocol => runtimeProtocolFamily(protocol)))

/**
 * Whether a base URL override applies to a script protocol, as the catalog
 * filter reads it: the legacy https, web and web_http spellings and the
 * versioned HTTP aliases are HTTP; an unknown (empty) protocol keeps every field.
 */
export function isBaseURLApplicable(protocol?: string): boolean {
  const trimmed = (protocol || '').trim().toLowerCase()
  if (!trimmed) return true
  const family = trimmed === 'https' || trimmed === 'web' || trimmed === 'web_http' ? 'http' : runtimeProtocolFamily(trimmed)
  return BASE_URL_PROTOCOLS.has(family)
}

/**
 * The Browser Emulation tab (HTTP replay identity and cache simulation) is
 * for HTTP-family groups; a browser group edits the new-user cache toggle
 * under HTTP Transport.
 */
export function isBrowserEmulationTabApplicable(protocol?: string): boolean {
  return isHTTPProtocol(protocol)
}

/**
 * The HTTP transport panels (request defaults, session and cache, connection,
 * timeouts, TLS, proxy, authentication) are for HTTP-family groups. A browser
 * group takes its proxy, credentials, certificates and timeouts from
 * config.browser; the http override section still applies to it for the one
 * row it honors (HTTP errors as warnings), which its Browser (Playwright)
 * sub-section edits.
 */
export function isHttpTransportTabApplicable(protocol?: string): boolean {
  return isHTTPProtocol(protocol)
}

/**
 * The rows of a browser emulation section the browser adapter reads (the
 * new-user cache rows), for a copy onto a browser group. Mirrors the backend
 * browserReadBrowserEmulation.
 */
export function browserReadBrowserEmulation<T extends { cache?: { new_user_each_iteration?: boolean; clear_cache_for_new_user?: boolean } }>(
  section: T | undefined,
): T | undefined {
  const cache = section?.cache
  if (!cache || (cache.new_user_each_iteration === undefined && cache.clear_cache_for_new_user === undefined)) return undefined
  const kept: { new_user_each_iteration?: boolean; clear_cache_for_new_user?: boolean } = {}
  if (cache.new_user_each_iteration !== undefined) kept.new_user_each_iteration = cache.new_user_each_iteration
  if (cache.clear_cache_for_new_user !== undefined) kept.clear_cache_for_new_user = cache.clear_cache_for_new_user
  return { cache: kept } as T
}

/**
 * WebSocket settings apply to WebSocket scripts and to HTTP scripts, whose ws_*
 * steps (LoadRunner web_websocket_*) run on the same config.websocket values.
 * Mirrors the backend fieldApplicableForProtocol("websocket").
 */
export function isWebSocketSettingsProtocol(protocol?: string): boolean {
  const family = runtimeProtocolFamily(protocol)
  return family === 'websocket' || family === 'http' || family === 'https' || family === 'web' || family === 'web_http'
}

/** Whether a script's steps (init, actions, teardown, nested) include a ws_* action. */
export function scriptUsesWebSocketSteps(script?: { init?: unknown[]; actions?: unknown[]; teardown?: unknown[] }): boolean {
  if (!script) return false
  const stack: unknown[] = [...(script.init ?? []), ...(script.actions ?? []), ...(script.teardown ?? [])]
  while (stack.length > 0) {
    const node = stack.pop()
    if (!node || typeof node !== 'object') continue
    if (Array.isArray(node)) {
      stack.push(...node)
      continue
    }
    const record = node as Record<string, unknown>
    if (typeof record.type === 'string' && record.type.trim().toLowerCase().startsWith('ws_')) return true
    for (const value of Object.values(record)) {
      if (value && typeof value === 'object') stack.push(value)
    }
  }
  return false
}

export function isRuntimeFieldApplicable(field: RuntimeFieldKey, protocol?: string): boolean {
  const isBrowser = (protocol || '').trim().toLowerCase() === 'browser'
  switch (field) {
    case 'browser':
    case 'browser_config':
      return isBrowser
    case 'http':
      // HTTP transport applies to HTTP-family protocols; the browser protocol
      // reads only HTTP errors as warnings from it (browserReadHTTP), so the
      // section stays applicable there for that row.
      return isHTTPProtocol(protocol) || isBrowser
    case 'results':
      // Property analytics and CSV exports run for every protocol; exchange
      // capture inside the section is gated by isExchangeCaptureApplicable.
      return true
    case 'websocket':
      return isWebSocketSettingsProtocol(protocol)
    case 'web_runtime':
      return isBrowser || isHTTPProtocol(protocol)
    case 'browser_emulation':
      // Browser emulation drives the HTTP replay engine; the browser adapter
      // reads only its new-user cache rows (browserReadBrowserEmulation).
      return isHTTPProtocol(protocol) || isBrowser
    case 'java_vuser':
      return (protocol || '').trim().toLowerCase() === 'java_vuser'
    default:
      return true
  }
}

/** An override draft with no fields set — i.e. "inherit everything". */
export const EMPTY_RUNTIME_DRAFT: ScenarioRuntimeSettingsDraft = {
  log_level: '',
  auto_transactions: '',
}

/**
 * errorHandlingFromDraft extracts all 9 ErrorHandlingConfig fields from a
 * ScenarioRuntimeSettingsDraft (resolving flat fields with fallback to
 * draft.error_handling). Returns undefined when no field is set.
 */
export function errorHandlingFromDraft(draft?: ScenarioRuntimeSettingsDraft): ErrorHandlingConfig | undefined {
  if (!draft) return undefined
  const base = draft.error_handling
  const continueOnError = draft.continue_on_error !== undefined ? draft.continue_on_error : base?.continue_on_error
  const snapshotOnError = draft.snapshot_on_error !== undefined ? draft.snapshot_on_error : base?.snapshot_on_error
  const failTransactionOnErrorMessage =
    draft.fail_transaction_on_error_message !== undefined
      ? draft.fail_transaction_on_error_message
      : base?.fail_transaction_on_error_message
  const maxRetries = draft.max_retries !== undefined ? draft.max_retries : base?.max_retries
  const retryDelayMs = draft.retry_delay_ms !== undefined ? draft.retry_delay_ms : base?.retry_delay_ms
  const rawBackoff = draft.retry_backoff !== undefined ? draft.retry_backoff : base?.retry_backoff
  const retryBackoff = rawBackoff || undefined
  const rawRetryOn = draft.retry_on !== undefined ? draft.retry_on : base?.retry_on
  const retryOn = rawRetryOn && rawRetryOn.length > 0 ? [...rawRetryOn] : undefined
  const honorRetryAfter = draft.honor_retry_after !== undefined ? draft.honor_retry_after : base?.honor_retry_after
  const retryAfterMaxMs = draft.retry_after_max_ms !== undefined ? draft.retry_after_max_ms : base?.retry_after_max_ms

  if (
    continueOnError === undefined &&
    snapshotOnError === undefined &&
    failTransactionOnErrorMessage === undefined &&
    maxRetries === undefined &&
    retryDelayMs === undefined &&
    retryBackoff === undefined &&
    retryOn === undefined &&
    honorRetryAfter === undefined &&
    retryAfterMaxMs === undefined
  ) {
    return undefined
  }
  const out: ErrorHandlingConfig = {}
  if (continueOnError !== undefined) out.continue_on_error = continueOnError
  if (snapshotOnError !== undefined) out.snapshot_on_error = snapshotOnError
  if (failTransactionOnErrorMessage !== undefined) out.fail_transaction_on_error_message = failTransactionOnErrorMessage
  if (maxRetries !== undefined) out.max_retries = maxRetries
  if (retryDelayMs !== undefined) out.retry_delay_ms = retryDelayMs
  if (retryBackoff !== undefined) out.retry_backoff = retryBackoff
  if (retryOn !== undefined) out.retry_on = retryOn
  if (honorRetryAfter !== undefined) out.honor_retry_after = honorRetryAfter
  if (retryAfterMaxMs !== undefined) out.retry_after_max_ms = retryAfterMaxMs
  return out
}

/**
 * isRuntimeDraftEmpty reports whether a draft carries no actual override: it
 * describes no stored row (runtimeOverrideRowFromDraft), so a v1 draft pinning a
 * whole section with nothing set ({pacing: {}}, the {error_handling: {}} marker)
 * is not empty, because v1 applies that section whole.
 */
export function isRuntimeDraftEmpty(draft?: ScenarioRuntimeSettingsDraft): boolean {
  return runtimeOverrideRowFromDraft(draft) === undefined
}

/** A Java Env override carries no value when every field is unset/empty. */
function isJavaVuserSettingsEmpty(java?: RuntimeJavaVuserSettings): boolean {
  if (!java) return true
  return (
    !java.jdk_selection &&
    !java.jdk_home &&
    !(java.additional_vm_parameters && java.additional_vm_parameters.length > 0) &&
    !(java.classpath && java.classpath.length > 0) &&
    java.use_xbootclasspath === undefined &&
    java.dedicated_class_loader === undefined &&
    java.skip_parameter_evaluation === undefined &&
    !java.jvm_sharing &&
    !java.vusers_per_jvm &&
    !java.startup_timeout_ms &&
    !java.action_timeout_ms &&
    !java.param_left_brace &&
    !java.param_right_brace
  )
}

/**
 * runtimeDraftFromOverride converts a stored API override into the editor's draft
 * shape, so a saved scenario's per-group overrides load back into the editor.
 */
export function runtimeDraftFromOverride(stored?: PartialRuntimeSettingsOverride): ScenarioRuntimeSettingsDraft | undefined {
  // A stored partial row's listed leaf with no value (omitempty dropped a 0,
  // false or empty list) loads as the zero value the backend applies, so an
  // explicit zero override reads back as itself.
  return stored ? draftFromOverrideRow(withListedZeroValues(stored)) : undefined
}

function draftFromOverrideRow(override: PartialRuntimeSettingsOverride): ScenarioRuntimeSettingsDraft {
  const extension = override
  // A partial row's compact controls mirror its canonical sections, and the
  // flat error-handling controls carry only what it lists.
  const partial = isPartialRuntimeDraft(extension)
  const compactBrowser = partial && override.browser_config
    ? withoutUndefinedBrowserFields({
        headless: override.browser_config.headless ?? override.browser?.headless,
        device_profile: override.browser_config.device_profile || override.browser?.device_profile,
        touch_mode: override.browser_config.touch_mode ?? override.browser?.touch_mode,
        orientation: override.browser_config.orientation || override.browser?.orientation,
      })
    : override.browser
  return {
    iterations: partial ? (override.run_logic?.iterations || override.iterations) : override.iterations,
    // A null section is the run-only clear tombstone; an authoring draft has no such concept,
    // so it reads as the section simply being absent.
    pacing: override.pacing ?? undefined,
    think_time: override.think_time ?? undefined,
    browser: compactBrowser,
    log_level: (partial ? (override.log?.level || override.log_level) : override.log_level) || '',
    auto_transactions: (partial ? (override.run_logic?.auto_transactions || override.auto_transactions) : override.auto_transactions) || '',
    // A section applied whole may be `{}` with no field set (v1 applies any non-nil
    // section whole; a partial row may list it). The flat controls carry every set
    // field, so only a section with none needs the empty marker to keep its pin.
    ...(override.error_handling && errorHandlingFromDraft({ ...EMPTY_RUNTIME_DRAFT, error_handling: override.error_handling }) === undefined
      ? { error_handling: {} }
      : {}),
    continue_on_error: override.error_handling?.continue_on_error,
    snapshot_on_error: override.error_handling?.snapshot_on_error,
    fail_transaction_on_error_message: override.error_handling?.fail_transaction_on_error_message,
    max_retries: override.error_handling?.max_retries,
    retry_delay_ms: override.error_handling?.retry_delay_ms,
    retry_backoff: override.error_handling?.retry_backoff,
    retry_on: override.error_handling?.retry_on ? [...override.error_handling.retry_on] : undefined,
    honor_retry_after: override.error_handling?.honor_retry_after,
    retry_after_max_ms: override.error_handling?.retry_after_max_ms,
    log: override.log,
    run_logic: override.run_logic,
    http: override.http,
    results: override.results,
    websocket: override.websocket,
    web_runtime: override.web_runtime,
    browser_config: override.browser_config,
    browser_emulation: override.browser_emulation,
    java_vuser: override.java_vuser ? { ...override.java_vuser } : undefined,
    base_url: override.base_url,
    env: override.env ? { ...override.env } : undefined,
    redaction_rules: override.redaction_rules ? override.redaction_rules.map(rule => ({ ...rule })) : undefined,
    transaction_sla: override.transaction_sla ? structuredClone(override.transaction_sla) : undefined,
    ...(extension.soap !== undefined ? { soap: structuredClone(extension.soap) } : {}),
    ...protocolSectionsOf(extension),
    ...(partial ? { override_fields: normalizeRuntimeOverrideFields(extension.override_fields) } : {}),
  }
}

/** Deep copies of the native protocol sections a row carries (a null section reads as absent). */
export function protocolSectionsOf(source: RuntimeProtocolOverrideSections): RuntimeProtocolOverrideSections {
  const out: Record<string, unknown> = {}
  for (const section of RUNTIME_PROTOCOL_OVERRIDE_SECTIONS) {
    const value = source[section]
    if (value !== undefined && value !== null) out[section] = structuredClone(value)
  }
  return out as RuntimeProtocolOverrideSections
}

function withoutUndefinedBrowserFields(browser: RuntimeBrowserSettings): RuntimeBrowserSettings | undefined {
  const entries = Object.entries(browser).filter(([, value]) => value !== undefined && value !== '')
  return entries.length > 0 ? Object.fromEntries(entries) as RuntimeBrowserSettings : undefined
}

/**
 * overrideFromRuntimeDraft converts the editor's draft shape (flat
 * continue/snapshot booleans) into the API RuntimeSettingsOverride shape used by
 * the formatters and the scenario payload. Returns undefined for an empty draft.
 */
export function overrideFromRuntimeDraft(draft?: ScenarioRuntimeSettingsDraft): PartialRuntimeSettingsOverride | undefined {
  // A partial draft is the row it will be stored as (only its listed paths); a v1
  // draft is its v1 row, every whole section it pins included.
  return runtimeOverrideRowFromDraft(draft)
}

/** The override payload shape the scenario and create-test APIs accept. */
export type RuntimeOverridePayload = RuntimeProtocolOverrideSections & {
  iterations?: number
  pacing?: PacingConfig
  think_time?: ThinkTimeConfig
  browser?: Pick<BrowserConfig, 'headless' | 'device_profile' | 'touch_mode' | 'orientation'>
  log_level?: string
  auto_transactions?: string
  error_handling?: ErrorHandlingConfig
  log?: LogConfig
  run_logic?: RunLogicConfig
  http?: HTTPConfig
  results?: ScriptResultsConfig
  websocket?: WebSocketConfig
  web_runtime?: WebRuntimeConfig
  browser_config?: BrowserConfig
  browser_emulation?: BrowserEmulationConfig
  java_vuser?: RuntimeJavaVuserSettings
  soap?: SOAPConfig
  base_url?: string
  env?: Record<string, string>
  redaction_rules?: Array<{ name?: string, pattern: string, replacement?: string }>
  transaction_sla?: TransactionSLAConfig
  override_fields?: string[]
}

// hasJavaVuserOverride mirrors isJavaVuserSettingsEmpty: a {} or all-empty
// Java Env section carries no override and is not serialized.
function hasJavaVuserOverride(java?: RuntimeJavaVuserSettings): java is RuntimeJavaVuserSettings {
  return !isJavaVuserSettingsEmpty(java)
}

/**
 * legacyRuntimeOverridePayload is the v1 (no override_fields) request body for
 * a draft: compact aliases are dropped where their canonical section is
 * authored. v1 applies every non-nil section whole (applyRuntimeOverrides), so
 * an untyped pacing, a field-less think_time and an error_handling section with
 * no field set (the draft's empty marker) are kept: a stored v1 row the user
 * does not edit round-trips through it unchanged. A null section is the
 * run-only clear tombstone; it does not shadow its alias (JSON null is nil).
 */
export function legacyRuntimeOverridePayload(runtimeSettings: ScenarioRuntimeSettingsDraft): RuntimeOverridePayload | undefined {
  const hasCanonicalRunLogic = runtimeSettings.run_logic != null
  const hasCanonicalLog = runtimeSettings.log != null
  const hasCanonicalBrowser = runtimeSettings.browser_config != null
  const pacing = runtimeSettings.pacing != null ? { ...runtimeSettings.pacing } : undefined
  const thinkTime = runtimeSettings.think_time != null ? { ...runtimeSettings.think_time } : undefined
  const browser = !hasCanonicalBrowser && runtimeSettings.browser && (
    runtimeSettings.browser.headless !== undefined
    || runtimeSettings.browser.device_profile
    || runtimeSettings.browser.touch_mode !== undefined
    || runtimeSettings.browser.orientation
  )
    ? { ...runtimeSettings.browser }
    : undefined

  const errorHandling = errorHandlingFromDraft(runtimeSettings) ?? (runtimeSettings.error_handling != null ? {} : undefined)
  const hasErrorHandling = errorHandling !== undefined

  const javaVuser = hasJavaVuserOverride(runtimeSettings.java_vuser) ? runtimeSettings.java_vuser : undefined

  if ((!hasCanonicalRunLogic && runtimeSettings.iterations === undefined) && !pacing && !thinkTime && !browser && (!hasCanonicalLog && !runtimeSettings.log_level) && (!hasCanonicalRunLogic && !runtimeSettings.auto_transactions) && !hasErrorHandling && !runtimeSettings.log && !runtimeSettings.run_logic && !runtimeSettings.http && runtimeSettings.results === undefined && runtimeSettings.websocket === undefined && !runtimeSettings.web_runtime && !runtimeSettings.browser_config && !runtimeSettings.browser_emulation && !javaVuser && runtimeSettings.soap === undefined && RUNTIME_PROTOCOL_OVERRIDE_SECTIONS.every(section => runtimeSettings[section] === undefined) && !runtimeSettings.base_url && !runtimeSettings.env && !runtimeSettings.redaction_rules && runtimeSettings.transaction_sla === undefined) {
    return undefined
  }

  return {
    ...(!hasCanonicalRunLogic && runtimeSettings.iterations !== undefined
      ? { iterations: Number(runtimeSettings.iterations) }
      : {}),
    ...(pacing ? { pacing } : {}),
    ...(thinkTime ? { think_time: thinkTime } : {}),
    ...(browser ? { browser } : {}),
    ...(!hasCanonicalLog && runtimeSettings.log_level ? { log_level: runtimeSettings.log_level } : {}),
    ...(!hasCanonicalRunLogic && runtimeSettings.auto_transactions
      ? { auto_transactions: runtimeSettings.auto_transactions }
      : {}),
    ...(errorHandling ? { error_handling: errorHandling } : {}),
    ...(runtimeSettings.log !== undefined ? { log: runtimeSettings.log } : {}),
    ...(runtimeSettings.run_logic !== undefined ? { run_logic: runtimeSettings.run_logic } : {}),
    ...(runtimeSettings.http !== undefined ? { http: runtimeSettings.http } : {}),
    ...(runtimeSettings.results !== undefined ? { results: structuredClone(runtimeSettings.results) } : {}),
    ...(runtimeSettings.websocket !== undefined ? { websocket: structuredClone(runtimeSettings.websocket) } : {}),
    ...(runtimeSettings.web_runtime !== undefined ? { web_runtime: runtimeSettings.web_runtime } : {}),
    ...(runtimeSettings.browser_config !== undefined ? { browser_config: runtimeSettings.browser_config } : {}),
    ...(runtimeSettings.browser_emulation !== undefined ? { browser_emulation: runtimeSettings.browser_emulation } : {}),
    ...(javaVuser ? { java_vuser: { ...javaVuser } } : {}),
    ...(runtimeSettings.soap !== undefined ? { soap: structuredClone(runtimeSettings.soap) } : {}),
    ...protocolSectionsOf(runtimeSettings),
    ...(runtimeSettings.base_url !== undefined ? { base_url: runtimeSettings.base_url } : {}),
    ...(runtimeSettings.env ? { env: { ...runtimeSettings.env } } : {}),
    ...(runtimeSettings.redaction_rules ? { redaction_rules: runtimeSettings.redaction_rules.map(rule => ({ ...rule })) } : {}),
    ...(runtimeSettings.transaction_sla !== undefined ? { transaction_sla: structuredClone(runtimeSettings.transaction_sla) } : {}),
  }
}

export function formatLog(log?: RuntimeSettingsOverride['log']): string | null {
  if (!log) return null
  const parts: string[] = []
  if (log.level) parts.push(optionLabel(LOG_LEVEL_OPTIONS, log.level))
  if (log.on_error_only) parts.push('on-error only')
  if (log.extended_options?.length) parts.push(`${log.extended_options.length} option${log.extended_options.length === 1 ? '' : 's'}`)
  // Tri-state: render whenever explicitly set (including false), so a log layer
  // whose only content is `redact_run_evidence: false` still formats to a non-null
  // string. A truthiness guard would make that layer look empty and
  // formatEffectiveRuntimeField would mis-attribute the effective value upward.
  if (log.redact_run_evidence !== undefined) {
    parts.push(log.redact_run_evidence ? 'redact run evidence' : 'no run-evidence redaction')
  }
  return parts.length > 0 ? parts.join(' · ') : null
}

export function formatRunLogic(runLogic?: RuntimeSettingsOverride['run_logic']): string | null {
  if (!runLogic) return null
  const parts: string[] = []
  if (runLogic.workload_model) parts.push(`${optionLabel(WORKLOAD_MODEL_OPTIONS, runLogic.workload_model)} workload`)
  if (runLogic.iterations) parts.push(`${runLogic.iterations} ${runLogic.iterations === 1 ? 'iteration' : 'iterations'}`)
  // global_iterations is a fleet-wide shared cap, distinct from per-VUser
  // iterations — surface it here (rather than conflated into the Iterations row).
  if (runLogic.global_iterations) parts.push(`${runLogic.global_iterations} ${runLogic.global_iterations === 1 ? 'iteration' : 'iterations'} shared by all VUsers`)
  if (runLogic.auto_transactions) parts.push(`Automatic transactions: ${optionLabel(AUTO_TRANSACTIONS_OPTIONS, runLogic.auto_transactions)}`)
  if (runLogic.block_scheduling) parts.push(`Block scheduling: ${optionLabel(BLOCK_SCHEDULING_OPTIONS, runLogic.block_scheduling)}`)
  return parts.length > 0 ? parts.join(' · ') : null
}

export function formatHTTP(http?: RuntimeSettingsOverride['http']): string | null {
  if (!http) return null
  const parts: string[] = []
  if (http.version) parts.push(formatHTTPVersion(http.version))
  if (http.tls?.min_version) parts.push(`TLS ${http.tls.min_version}`)
  if (http.proxy_mode && http.proxy_mode !== 'none') parts.push('proxy')
  if (http.request_timeout_ms) parts.push(`${formatMillisecondsWithHint(http.request_timeout_ms)} timeout`)
  const headerCount = http.default_headers ? Object.keys(http.default_headers).length : 0
  if (headerCount) parts.push(`${headerCount} ${headerCount === 1 ? 'header' : 'headers'}`)
  return parts.length > 0 ? parts.join(' · ') : 'configured'
}

export function formatWebRuntime(webRuntime?: RuntimeSettingsOverride['web_runtime']): string | null {
  if (!webRuntime) return null
  const parts: string[] = []
  const count = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`
  if (webRuntime.source_ips?.length) parts.push(count(webRuntime.source_ips.length, 'source IP', 'source IPs'))
  if (webRuntime.network_profiles?.length) parts.push(count(webRuntime.network_profiles.length, 'profile', 'profiles'))
  if (webRuntime.content_checks?.length) parts.push(count(webRuntime.content_checks.length, 'check', 'checks'))
  if (webRuntime.additional_attributes && Object.keys(webRuntime.additional_attributes).length) parts.push('attributes')
  return parts.length > 0 ? parts.join(' · ') : 'configured'
}

export function formatBrowserEmulation(emulation?: RuntimeSettingsOverride['browser_emulation']): string | null {
  if (!emulation) return null
  const parts: string[] = []
  if (emulation.mode === 'custom') {
    parts.push('Custom UA')
  } else if (emulation.mode === 'specific') {
    const browser = [emulation.browser_type, emulation.browser_version].filter(Boolean).join(' ')
    if (browser) parts.push(browser)
    if (emulation.platform) parts.push(emulation.platform)
  }
  if (emulation.language) parts.push(emulation.language)
  const cache = emulation.cache
  if (cache?.simulate_cache) parts.push('cache')
  if (cache?.download_non_html_resources) parts.push('resources')
  if (cache?.new_user_each_iteration) parts.push('new user/iter')
  if (cache?.simulate_prefetch) parts.push('prefetch')
  return parts.length > 0 ? parts.join(' · ') : 'configured'
}

export function formatBrowserConfig(browser?: RuntimeSettingsOverride['browser_config']): string | null {
  if (!browser) return null
  const parts: string[] = []
  if (browser.device_profile) parts.push(browser.device_profile)
  if (browser.orientation) parts.push(browser.orientation)
  if (browser.headless !== undefined) parts.push(browser.headless ? 'Headless' : 'Headed')
  return parts.length > 0 ? parts.join(' · ') : 'configured'
}

/**
 * runtimeOverrideFromScriptConfig projects a script's DSL config into the override
 * shape so the existing formatters can render the script's *actual* values as the
 * lowest resolution layer (below scenario default and group override). This is what
 * lets the Effective value column show the real script value (e.g. "Fixed delay ·
 * 250ms") instead of a generic "Script value" placeholder. Fields with no
 * script-config equivalent are left unset and fall through to the engine-default
 * label.
 */
export function runtimeOverrideFromScriptConfig(config?: ScriptConfig): PartialRuntimeSettingsOverride | undefined {
  if (!config) return undefined
  const browser = config.browser
  return {
    // runtimeSettingsFromScriptConfig projects a non-zero SOAP section too, so
    // Apply to groups and the inherited view see the script's SOAP settings.
    ...(hasNonZeroValue(config.soap) ? { soap: structuredClone(config.soap) } : {}),
    // runtimeProtocolSectionsFromScriptConfig projects each non-zero native
    // protocol section the same way.
    ...scriptProtocolSections(config),
    iterations: config.run_logic?.iterations,
    pacing: config.pacing,
    think_time: config.think_time,
    browser: browser
      ? {
          headless: browser.headless,
          device_profile: browser.device_profile,
          touch_mode: browser.touch_mode,
          orientation: browser.orientation,
        }
      : undefined,
    log_level: config.log?.level,
    auto_transactions: config.run_logic?.auto_transactions,
    error_handling: config.error_handling,
    transaction_sla: config.transaction_sla ? structuredClone(config.transaction_sla) : undefined,
    log: config.log,
    run_logic: config.run_logic,
    http: config.http,
    results: config.results,
    websocket: config.websocket,
    web_runtime: config.web_runtime,
    browser_config: config.browser,
    browser_emulation: config.browser_emulation,
    java_vuser: config.java_vuser
      ? {
          jdk_selection: config.java_vuser.jdk_selection,
          jdk_home: config.java_vuser.jdk_home,
          additional_vm_parameters: config.java_vuser.additional_vm_parameters,
          classpath: config.java_vuser.classpath,
          use_xbootclasspath: config.java_vuser.use_xbootclasspath,
          dedicated_class_loader: config.java_vuser.dedicated_class_loader,
          skip_parameter_evaluation: config.java_vuser.skip_parameter_evaluation,
          jvm_sharing: config.java_vuser.jvm_sharing,
          vusers_per_jvm: config.java_vuser.vusers_per_jvm,
          startup_timeout_ms: config.java_vuser.startup_timeout_ms,
          action_timeout_ms: config.java_vuser.action_timeout_ms,
          param_left_brace: config.java_vuser.param_left_brace,
          param_right_brace: config.java_vuser.param_right_brace,
        }
      : undefined,
    base_url: config.base_url || undefined,
  }
}

function scriptProtocolSections(config: ScriptConfig): RuntimeProtocolOverrideSections {
  const out: Record<string, unknown> = {}
  const sections = config as unknown as Record<string, unknown>
  for (const section of RUNTIME_PROTOCOL_OVERRIDE_SECTIONS) {
    if (hasNonZeroValue(sections[section])) out[section] = structuredClone(sections[section])
  }
  return out as RuntimeProtocolOverrideSections
}

/**
 * formatEffectiveRuntimeField renders a single field's effective value with a source
 * label, resolving group override → scenario default → script default. Pass `script`
 * (project a ScriptConfig via runtimeOverrideFromScriptConfig) so the script's actual
 * value is shown when no override applies. Only when no layer carries a concrete value
 * does it fall back to scriptDefaultLabel.
 */
export function formatEffectiveRuntimeField(
  field: RuntimeFieldKey,
  group: RuntimeSettingsOverride | undefined,
  scenario: RuntimeSettingsOverride | undefined,
  script?: RuntimeSettingsOverride,
  engineDefault?: RuntimeSettingsOverride,
  fallbackLabel = 'Engine default',
): { value: string; source: RuntimeFieldSource } {
  return prepareEffectiveRuntimeFieldFormatter(group, scenario, script, engineDefault, fallbackLabel)(field)
}

/**
 * formatEffectiveRuntimeField for many fields of one Summary: the group and
 * scenario rows are read once here, not once per field.
 */
export function prepareEffectiveRuntimeFieldFormatter(
  group: RuntimeSettingsOverride | undefined,
  scenario: RuntimeSettingsOverride | undefined,
  script?: RuntimeSettingsOverride,
  engineDefault?: RuntimeSettingsOverride,
  fallbackLabel = 'Engine default',
): (field: RuntimeFieldKey) => { value: string; source: RuntimeFieldSource } {
  const summary = prepareRuntimeSummaryRows(group, scenario)
  return field => {
    if (field === 'error_handling') return formatEffectiveErrorHandling(summary, script, engineDefault)
    const resolved = resolveEffectiveRuntimeField(field, EFFECTIVE_RUNTIME_FIELD_FORMATTERS[field], summary, script, engineDefault)
    // When even the engine config formats to null — e.g. a false/zero default dropped
    // by JSON omitempty, or a purely behavioral default — fall back to a descriptive
    // label so the effective value is never a blank placeholder.
    return resolved.value === null ? { value: ENGINE_FALLBACK_LABEL[field] ?? fallbackLabel, source: resolved.source } : { value: resolved.value, source: resolved.source }
  }
}

/** The group and scenario rows one Summary reads, each read once for all its fields. */
interface RuntimeSummaryRows {
  group: RuntimeSettingsOverride | undefined
  scenario: RuntimeSettingsOverride | undefined
  /** For resolveRuntimeRowsValue: [group, scenario]. */
  rows: PreparedRuntimeRows
  /** For runtimeSectionSource / effectiveRuntimeSection: [group, scenario]. */
  layers: ReadonlyArray<PreparedRuntimeLayer | undefined>
}

function prepareRuntimeSummaryRows(group: RuntimeSettingsOverride | undefined, scenario: RuntimeSettingsOverride | undefined): RuntimeSummaryRows {
  return {
    group,
    scenario,
    rows: prepareRuntimeRows([group, scenario]),
    layers: [prepareRuntimeLayer(group), prepareRuntimeLayer(scenario)],
  }
}

const EFFECTIVE_RUNTIME_FIELD_FORMATTERS: Record<RuntimeFieldKey, (o?: RuntimeSettingsOverride) => string | null> = {
    // iterations/log_level/auto_transactions can be set either as the legacy
    // top-level field or promoted into the run_logic/log section (the section tab
    // handlers clear the top-level field when they do). Resolve both so a value
    // edited in its section tab is still attributed to this layer in the summary.
    iterations: (o) => formatIterations(o?.iterations ?? o?.run_logic?.iterations),
    pacing: (o) => formatPacing(o?.pacing),
    think_time: (o) => formatThinkTime(o?.think_time),
    browser: (o) => formatBrowserSummary(o?.browser),
    log_level: (o) => formatLogLevel(o?.log_level ?? o?.log?.level),
    auto_transactions: (o) => formatAutoTransactions(o?.auto_transactions ?? o?.run_logic?.auto_transactions),
    error_handling: (o) => formatErrorHandling(o?.error_handling),
    log: (o) => formatLog(o?.log),
    run_logic: (o) => formatRunLogic(o?.run_logic),
    http: (o) => formatHTTP(o?.http),
    results: (o) => o?.results?.message_detail ? `Capture: ${o.results.message_detail.mode || 'default'}` : null,
    websocket: (o) => formatWebSocket(o?.websocket),
    web_runtime: (o) => formatWebRuntime(o?.web_runtime),
    browser_config: (o) => formatBrowserConfig(o?.browser_config),
    browser_emulation: (o) => formatBrowserEmulation(o?.browser_emulation),
    java_vuser: (o) => formatJavaVuserSummary(o?.java_vuser),
}

/**
 * The layer chain behind formatEffectiveRuntimeField: the partial rows, then the v1
 * group and scenario rows, the script and the engine default. `value` is null when
 * the winning layer formats empty (a v1 section it carries whole) or none applies.
 */
function resolveEffectiveRuntimeField(
  field: RuntimeFieldKey,
  format: (o?: RuntimeSettingsOverride) => string | null,
  summary: RuntimeSummaryRows,
  script: RuntimeSettingsOverride | undefined,
  engineDefault: RuntimeSettingsOverride | undefined,
): { value: string | null; source: RuntimeFieldSource; layered: boolean } {
  const { group, scenario } = summary
  if (isPartialRuntimeDraft(group) || isPartialRuntimeDraft(scenario)) {
    const partial = formatPartialEffectiveRuntimeField(field, format, summary, script, engineDefault)
    if (partial) return { ...partial, layered: true }
  }
  for (const [layer, source] of [[group, 'group'], [scenario, 'scenario']] as const) {
    const layerValue = format(layer)
    if (layerValue !== null) return { value: layerValue, source, layered: true }
    // A v1 layer applies a section it carries whole (applyRuntimeOverrides), `{}` and
    // an untyped pacing included, so it supplies the field even when it formats empty.
    if (v1LayerCarriesSection(layer, field)) return { value: null, source, layered: true }
  }
  const scriptValue = format(script)
  if (scriptValue !== null) return { value: scriptValue, source: 'script', layered: true }
  // Engine default (served by /api/v1/dsl/config-defaults).
  const engineValue = format(engineDefault)
  return { value: engineValue, source: 'engine', layered: engineValue !== null }
}

/** Whether a stored row states continue-on-error: it supplies the path with a boolean
 *  (a v1 section omitting it, or a partial row not listing it, states nothing). */
function rowStatesContinueOnError(state: PartialRuntimeState | undefined): boolean | undefined {
  if (!state) return undefined
  const { index, value } = resolveRuntimeRowsValue('error_handling.continue_on_error', { prepared: true, states: [state] })
  return index === 0 && typeof value === 'boolean' ? value : undefined
}

/**
 * Continue-on-error as test creation resolves it (pkg/api continue_on_error_policy.go):
 * the group or scenario row only when it states a value, then the script, then the
 * scenario's enabled-by-default policy. `stated` is false for that policy default.
 */
export function resolveSummaryContinueOnError(
  group: RuntimeSettingsOverride | undefined,
  scenario: RuntimeSettingsOverride | undefined,
  script: RuntimeSettingsOverride | undefined,
): { value: boolean; source: RuntimeFieldSource; stated: boolean } {
  return summaryContinueOnError(prepareRuntimeRows([group, scenario]), script)
}

function summaryContinueOnError(
  rows: PreparedRuntimeRows,
  script: RuntimeSettingsOverride | undefined,
): { value: boolean; source: RuntimeFieldSource; stated: boolean } {
  const groupValue = rowStatesContinueOnError(rows.states[0])
  if (groupValue !== undefined) return { value: groupValue, source: 'group', stated: true }
  const scenarioValue = rowStatesContinueOnError(rows.states[1])
  if (scenarioValue !== undefined) return { value: scenarioValue, source: 'scenario', stated: true }
  const scriptValue = script?.error_handling?.continue_on_error
  if (typeof scriptValue === 'boolean') return { value: scriptValue, source: 'script', stated: true }
  return { value: true, source: 'scenario', stated: false }
}

/**
 * The Error handling Summary row: continue-on-error resolved on its own (it never
 * falls to the engine's stop-on-error), followed by snapshot and retries from the
 * normal layering, attributed to the most specific layer behind either part.
 */
function formatEffectiveErrorHandling(
  summary: RuntimeSummaryRows,
  script: RuntimeSettingsOverride | undefined,
  engineDefault: RuntimeSettingsOverride | undefined,
): { value: string; source: RuntimeFieldSource } {
  const withoutContinue = (o?: RuntimeSettingsOverride) => {
    if (!o?.error_handling) return null
    const rest = { ...o.error_handling }
    delete rest.continue_on_error
    return formatErrorHandling(rest)
  }
  const continueOnError = summaryContinueOnError(summary.rows, script)
  const rest = resolveEffectiveRuntimeField('error_handling', withoutContinue, summary, script, engineDefault)
  const value = [continueOnError.value ? 'Continue on error' : 'Stop on error', rest.value].filter(Boolean).join(' · ')
  const sources: RuntimeFieldSource[] = []
  if (continueOnError.stated) sources.push(continueOnError.source)
  if (rest.layered) sources.push(rest.source)
  if (sources.length === 0) return { value, source: continueOnError.source }
  // The most specific layer behind either part names the row (a v1 group `{}` that
  // clears retries stays a group override); a partial row already reads 'mixed'.
  return { value, source: SUMMARY_SOURCE_PRECEDENCE.find(source => sources.includes(source)) ?? sources[0] }
}

const SUMMARY_SOURCE_PRECEDENCE: readonly RuntimeFieldSource[] = ['mixed', 'group', 'scenario', 'script', 'engine']

/** The v1 wire section a summary field lives in, when v1 applies it whole. */
const V1_WHOLE_SECTION_KEY: Partial<Record<RuntimeFieldKey, keyof PartialRuntimeSettingsOverride>> = {
  results: 'results',
  iterations: 'run_logic',
  pacing: 'pacing',
  think_time: 'think_time',
  log_level: 'log',
  auto_transactions: 'run_logic',
  error_handling: 'error_handling',
  log: 'log',
  run_logic: 'run_logic',
  http: 'http',
  websocket: 'websocket',
  browser_config: 'browser_config',
  browser_emulation: 'browser_emulation',
}

function v1LayerCarriesSection(layer: RuntimeSettingsOverride | undefined, field: RuntimeFieldKey): boolean {
  const key = V1_WHOLE_SECTION_KEY[field]
  if (!layer || !key || isPartialRuntimeDraft(layer)) return false
  const value = (layer as PartialRuntimeSettingsOverride)[key]
  return value !== undefined && value !== null
}

/** The canonical leaf a compact summary field reads. */
const SUMMARY_FIELD_LEAF_PATH: Partial<Record<RuntimeFieldKey, string>> = {
  iterations: 'run_logic.iterations',
  log_level: 'log.level',
  auto_transactions: 'run_logic.auto_transactions',
}

/**
 * The Summary row for a field when a group or scenario layer is partial: each layer
 * contributes only the paths it lists, laid over the script (else engine) section, so a
 * group listing one HTTP timeout shows the inherited version and proxy beside it. The
 * source is the layer that lists the whole field, 'mixed' when the topmost layer that
 * lists anything in it lists only some of it, or undefined when no override layer
 * touches it (the caller falls back to the script/engine chain).
 */
function formatPartialEffectiveRuntimeField(
  field: RuntimeFieldKey,
  format: (o?: RuntimeSettingsOverride) => string | null,
  summary: RuntimeSummaryRows,
  script: RuntimeSettingsOverride | undefined,
  engineDefault: RuntimeSettingsOverride | undefined,
): { value: string | null; source: RuntimeFieldSource } | undefined {
  const leaf = SUMMARY_FIELD_LEAF_PATH[field]
  if (leaf) {
    const { index, value } = resolveRuntimeRowsValue(leaf, summary.rows)
    if (index < 0) return undefined
    const [section, key] = leaf.split('.')
    return { value: format({ [section]: { [key]: value } } as RuntimeSettingsOverride), source: index === 0 ? 'group' : 'scenario' }
  }
  const path = field === 'browser' || field === 'browser_config' ? 'browser' : field
  const wireKey = path === 'browser' ? 'browser_config' : path
  const source = runtimeSectionSource(path, summary.layers)
  if (!source) return undefined
  const lower = [script, engineDefault].find(layer => format(layer) !== null)
  const base = (lower as Record<string, unknown> | undefined)?.[wireKey]
    ?? (path === 'browser' ? (lower as RuntimeSettingsOverride | undefined)?.browser : undefined)
  const merged = effectiveRuntimeSection<unknown>(path, summary.layers, base)
  const row = (field === 'browser' ? { browser: merged } : { [wireKey]: merged }) as RuntimeSettingsOverride
  const layerSource: RuntimeFieldSource = source.layer === 0 ? 'group' : 'scenario'
  return { value: format(row), source: source.whole ? layerSource : 'mixed' }
}

// ---------------------------------------------------------------------------
// Partial overrides (override_fields)
//
// Mirrors the backend's versioned partial-override contract in pkg/api
// runtime_overrides.go: a row with a non-empty override_fields list applies
// only the listed canonical paths (applyRuntimeOverridesPartial /
// mergeRuntimeSettingsPartial); a row without one keeps the exact v1
// whole-section semantics. Every edit made through this model converts the
// draft to a partial row first — upgrading a stored v1 row by listing every
// path it effectively overrides (effectiveLegacyOverrideFields) so its meaning
// does not change — and then lists the edited path. A row nobody edits is
// never converted.
// ---------------------------------------------------------------------------

/**
 * Field structure of the override sections. It mirrors docs/dsl.schema.json
 * (which is generated from dsl.ScriptConfig) and is kept in step by a test,
 * not generated. Each entry lists a struct's JSON
 * fields; `name:Struct` recurses, `name:*` is a map (a whole leaf whose keys may
 * be addressed as `path.KEY`), and a bare name is a leaf (scalars and lists).
 * runtimeSettingsModel.test.ts ('keeps the override-section structure in step
 * with docs/dsl.schema.json') rebuilds it from the schema and compares, so a
 * DSL change that is not mirrored here fails that test.
 */
export const RUNTIME_OVERRIDE_SCHEMA: Readonly<Record<string, string>> = {
  ScriptConfig: 'base_url results:ResultsConfig websocket:WebSocketConfig pacing:PacingConfig think_time:ThinkTimeConfig error_handling:ErrorHandlingConfig transaction_sla:TransactionSLAConfig log:LogConfig run_logic:RunLogicConfig http:HTTPConfig web_runtime:WebRuntimeConfig soap:SOAPConfig browser:BrowserConfig browser_emulation:BrowserEmulationConfig kafka:KafkaConfig jms:JMSConfig eventhubs:EventHubsConfig grpc:GRPCConfig database:DatabaseConfig network:NetworkConfig appium:AppiumConfig java_http:JavaHTTPConfig',
  TransactionSLAConfig: 'default_required_met_pct default_threshold_ms transactions:*',
  AppiumAppConfig: 'build file:AppiumAppFile id ref version',
  AppiumAppFile: 'file_name sha256 size_bytes storage_ref',
  AppiumConfig: 'app:AppiumAppConfig capabilities:* devices element_timeout_ms evidence:AppiumEvidenceConfig metrics:AppiumMetricsConfig provider:AppiumProviderConfig server_url session_timeout_ms timing:AppiumTimingConfig',
  AppiumEvidenceConfig: 'device_log keep_pixels_after_sensitive_input relaunch_after_crash video video_segment_seconds',
  AppiumMetricsConfig: 'enabled interval_ms',
  AppiumProviderConfig: 'name options:*',
  AppiumTimingConfig: 'hub_correction probe settle stable_ms',
  AuthConfig: 'domain hosts password token type username',
  BrowserCacheSimulationConfig: 'cache_content_urls check_newer_versions clear_cache_for_new_user download_non_html_resources new_user_each_iteration simulate_cache simulate_prefetch',
  BrowserConfig: 'available_screen_height available_screen_width cache_content_urls cache_enabled capture_document_metrics capture_interactions capture_screenshots check_newer_versions client_certificates client_metrics device_profile download_resources engine ept_calibration experience_canary geolocation:BrowserGeolocation har_artifact_dir har_capture har_capture_policy har_sla_threshold_ms headless http_credentials:BrowserHTTPCredentials locale new_user_per_iteration orientation proxy:BrowserProxyConfig quic review_policy:BrowserReviewPolicy session:BrowserSessionConfig slow_mo_ms storage_state system_language timezone touch_mode traceparent user_agent viewport:BrowserViewport',
  BrowserEmulationConfig: 'browser_type browser_version cache:BrowserCacheSimulationConfig custom_user_agent language mode platform',
  BrowserGeolocation: 'accuracy latitude longitude',
  BrowserHTTPCredentials: 'origin password send username',
  BrowserProxyConfig: 'bypass password server username',
  BrowserReviewPolicy: 'allow_review_required allow_reviewed_javascript',
  BrowserSessionConfig: 'identities jwt:BrowserSessionJWT preflight_url start_gap_ms strategy',
  BrowserSessionJWT: 'audience client_id login_url private_key start_url',
  BrowserViewport: 'height width',
  DatabaseConfig: 'conn_max_lifetime_ms driver dsn dsn_secret max_idle_conns max_open_conns max_rows query_timeout_ms read_only rollback_on_teardown',
  DataFormattingConfig: 'auto_detect chain',
  DownloadFiltersConfig: 'hosts mode',
  ErrorHandlingConfig: 'continue_on_error fail_transaction_on_error_message honor_retry_after max_retries retry_after_max_ms retry_backoff retry_delay_ms retry_on snapshot_on_error',
  EventHubsConfig: 'auth_type checkpoint_container_url connection_string connection_string_secret consumer_group consumer_mode event_hub mock namespace observe_partition_tail owner_level partition_id partition_key processor_max_partitions start_position tail_poll_interval_ms timeout_ms',
  GRPCConfig: 'authority max_recv_msg_size metadata:* plain_text proto_files timeout_ms use_reflection',
  HTTPConfig: 'accept_encoding accept_language aura_recorded_failures auth:AuthConfig cache_enabled cache_excluded_mime_types cache_max_unused_iterations challenge_delay_ms clear_cookies_per_iteration connect_timeout_ms content_check_error_limit cookies_enabled default_header_list default_headers:* dns_cache fail_noncritical_resources html_excluded_mime_types html_parse_mode http_errors_as_warnings idle_timeout_ms ip_version keep_alive legacy_html_checks max_conns_per_host max_idle_conns max_meta_refresh max_redirects page_timeout_ms proxy:ProxyConfig proxy_mode quic:HTTPQUICConfig receive_buffer_bytes request_timeout_ms resource_timeout_as_warning tls:TLSConfig tls_timeout_ms traceparent traceparent_sampled user_agent version',
  HTTPQUICConfig: 'alt_svc_cache broken_ttl_ms handshake_timeout_ms keep_alive_ms max_idle_timeout_ms',
  JMSConfig: 'acknowledgement broker_url client_id delivery_mode destination destination_type message_vpn mock password properties:* provider reply_to subscription timeout_ms tls:JMSTLSConfig username',
  JMSTLSConfig: 'ca_cert_secret insecure_skip_verify trust_store_ref',
  JavaHTTPConfig: 'accept body_encoding codec content_type extractor_type helper_mode object_schema preserve_binary_result request_mapping:* response_mapping:*',
  KafkaConfig: 'acks auto_offset_reset brokers client_id compression consumer_group consumer_transactions idempotence isolation_level max_message_bytes mock oauth:KafkaOAuthConfig oauth_scope partition_strategy partitions producer:KafkaProducerConfig profile properties:* sasl_mechanism sasl_password sasl_password_secret sasl_username schema schema_id schema_registry_url security_protocol serialization subject timeout_ms tls:KafkaTLSConfig topic transactional_id',
  KafkaOAuthConfig: 'authentication_method client_id client_secret client_secret_ref mode scope token_url',
  KafkaProducerConfig: 'admission_timeout_ms batch_bytes buffer_bytes delivery_timeout_ms linger_ms max_in_flight_requests request_timeout_ms retries',
  KafkaTLSConfig: 'ca_cert_file client_cert_file client_key_file insecure_skip_verify max_version min_version',
  LogConfig: 'error_buffer_bytes extended_options level max_response_bytes on_error_only redact_run_evidence',
  MessageDetailConfig: 'include_resources max_item_bytes max_items max_total_bytes mode sample_rate',
  NetworkConfig: 'address base_dn from host password port subprotocol timeout_ms tls to username',
  NetworkSimulationConfig: 'bandwidth_kbps jitter_ms latency_ms mode packet_loss_pct preset',
  PacingConfig: 'arrival_process burstiness delay_ms interval_ms max_delay_ms max_interval_ms min_delay_ms min_interval_ms quota:QuotaPacingConfig rate_stages seed tps type',
  ProtocolMixExpectation: 'max_fallback_ratio max_quic_failure_ratio min_samples',
  ProxyConfig: 'no_proxy pac_url password url username',
  QuotaPacingConfig: 'adaptive_aimd burst_tokens default_tokens estimated_tokens_per_request headroom_ratio rpm tpm',
  ResultsConfig: 'csv_exports message_detail:MessageDetailConfig property_analytics protocol_mix:ProtocolMixExpectation',
  RunLogicConfig: 'action_sequence auto_transactions block_scheduling blocks global_iterations iterations max_in_flight max_transactions termination_mode workload_model',
  SOAPConfig: 'fault_handling:SOAPFaultHandlingConfig namespaces:* version ws_security:SOAPWSSecurityConfig',
  SOAPFaultHandlingConfig: 'fail_on_fault',
  SOAPTimestampConfig: 'ttl_seconds',
  SOAPUsernameTokenConfig: 'created nonce password password_type username',
  SOAPWSSecurityConfig: 'timestamp:SOAPTimestampConfig username_token:SOAPUsernameTokenConfig',
  StreamingConfig: 'bandwidth_estimation buffer_size_seconds fixed_bitrate_kbps mode',
  TLSConfig: 'ca_cert_file client_cert_file client_key_file insecure_skip_verify max_version min_version',
  ThinkTimeConfig: 'distribution force ignore limit_ms max_ms max_percent mean_ms min_ms min_percent multiplier std_ms type',
  WebRuntimeConfig: 'additional_attributes:* content_checks data_formatting:DataFormattingConfig download_filters:DownloadFiltersConfig network_profiles network_simulation:NetworkSimulationConfig source_ips streaming:StreamingConfig',
  WebSocketConfig: 'callback_interval_ms compression max_message_size origin read_timeout_ms reconnect subprotocol write_timeout_ms',
}

/** The script-owned Java Env fields a runtime override may set (RuntimeJavaVuserOverride). */
export const JAVA_VUSER_OVERRIDE_FIELDS = [
  'jdk_selection',
  'jdk_home',
  'additional_vm_parameters',
  'classpath',
  'use_xbootclasspath',
  'dedicated_class_loader',
  'skip_parameter_evaluation',
  'jvm_sharing',
  'vusers_per_jvm',
  'startup_timeout_ms',
  'action_timeout_ms',
  'param_left_brace',
  'param_right_brace',
] as const

/**
 * The native protocol override sections, in the backend's order (pkg/api
 * runtimeProtocolOverrideSections). Each is the JSON key on both the override
 * and the script config, an override_fields top section and an apply-to-groups
 * field. Without override_fields a section replaces the script's whole section.
 */
export const RUNTIME_PROTOCOL_OVERRIDE_SECTIONS = ['kafka', 'jms', 'eventhubs', 'grpc', 'database', 'network', 'appium', 'java_http'] as const satisfies readonly RuntimeProtocolSectionKey[]

/**
 * Every protocol family with protocol-gated runtime sections, for a mount that
 * spans every group: a plan entry's row applies to every group of the scenario
 * it runs (execution plans accept the native sections from schema 1), and the
 * Create Test and scenario-default editors offer every section until a group
 * is added.
 */
export const ALL_RUNTIME_SECTION_PROTOCOLS: readonly string[] = ['http', 'browser', 'java_vuser', 'websocket', 'soap', ...RUNTIME_PROTOCOL_OVERRIDE_SECTIONS]

/** dsl.ProtocolFamily: the http/N spellings are http and every jms-* variant is jms. */
export function runtimeProtocolFamily(protocol?: string): string {
  const trimmed = (protocol || '').trim().toLowerCase()
  if (trimmed === 'http/1.1' || trimmed === 'http/2' || trimmed === 'http/3') return 'http'
  if (trimmed.startsWith('jms-')) return 'jms'
  return trimmed
}

const HTTP_FAMILY_PROTOCOLS: ReadonlySet<string> = new Set(['http', 'soap', 'java_http'])

/**
 * dsl.IsHTTPFamilyProtocol: the script protocols the HTTP replay adapter runs
 * (http and its versioned aliases, soap, java_http), in any letter case.
 */
export function isHTTPFamilyProtocol(protocol?: string): boolean {
  return HTTP_FAMILY_PROTOCOLS.has(runtimeProtocolFamily(protocol))
}

/** runtimeProtocolFieldApplies: a native protocol section applies only to its own protocol family. */
export function isRuntimeProtocolSectionApplicable(section: RuntimeProtocolSectionKey, protocol?: string): boolean {
  return runtimeProtocolFamily(protocol) === section
}

const schemaStructCache = new Map<string, Map<string, string>>()

function schemaStruct(name: string): Map<string, string> | undefined {
  const cached = schemaStructCache.get(name)
  if (cached) return cached
  const spec = RUNTIME_OVERRIDE_SCHEMA[name]
  if (spec === undefined) return undefined
  const fields = new Map<string, string>()
  for (const entry of spec.split(' ')) {
    if (!entry) continue
    const [field, kind = ''] = entry.split(':')
    fields.set(field, kind)
  }
  schemaStructCache.set(name, fields)
  return fields
}

/** What a canonical override path addresses. */
type OverridePathShape =
  | { kind: 'struct'; struct: string; segments: string[] }
  | { kind: 'map'; segments: string[] }
  | { kind: 'map_key'; segments: string[] }
  | { kind: 'leaf'; segments: string[] }
  | { kind: 'env' }
  | { kind: 'env_key'; key: string }
  | { kind: 'redaction_rules' }
  | { kind: 'java_vuser' }
  | { kind: 'java_vuser_field'; field: string }

/**
 * normalizeRuntimeOverrideFieldPath mirrors normalizeOneRuntimeOverrideField:
 * it accepts the `config.` prefix, the compact aliases (iterations, log_level,
 * auto_transactions, browser_config), `env.KEY`, `java_vuser.FIELD`, and
 * section/leaf paths that walk the DSL struct tags, with a map field's key
 * taken verbatim from the rest of the path. It returns undefined for a path the
 * API would reject.
 */
export function normalizeRuntimeOverrideFieldPath(raw: string): string | undefined {
  let trimmed = (raw ?? '').trim()
  if (!trimmed) return undefined
  if (trimmed.toLowerCase().startsWith('config.')) {
    trimmed = trimmed.slice('config.'.length).trim()
    if (!trimmed) return undefined
  }
  let lower = trimmed.toLowerCase()
  switch (lower) {
    case 'iterations':
      return 'run_logic.iterations'
    case 'log_level':
      return 'log.level'
    case 'auto_transactions':
      return 'run_logic.auto_transactions'
    case 'browser_config':
      return 'browser'
    case 'env':
    case 'redaction_rules':
      return lower
  }
  if (lower.startsWith('browser_config.')) {
    trimmed = 'browser.' + trimmed.slice('browser_config.'.length)
    lower = trimmed.toLowerCase()
  }
  if (lower.startsWith('env.')) {
    const key = trimmed.slice('env.'.length).trim()
    return key ? `env.${key}` : undefined
  }
  if (lower === 'java_vuser') return 'java_vuser'
  if (lower.startsWith('java_vuser.')) {
    const sub = lower.slice('java_vuser.'.length).trim()
    if (!sub || sub.includes('.')) return undefined
    return (JAVA_VUSER_OVERRIDE_FIELDS as readonly string[]).includes(sub) ? `java_vuser.${sub}` : undefined
  }
  const segments = trimmed.split('.')
  const root = schemaStruct('ScriptConfig')
  if (!root?.has(segments[0].trim().toLowerCase())) return undefined
  const canonical: string[] = []
  let current = 'ScriptConfig'
  for (let i = 0; i < segments.length; i++) {
    const seg = segments[i].trim()
    if (!seg) return undefined
    const fields = schemaStruct(current)
    const kind = fields?.get(seg.toLowerCase())
    if (kind === undefined) return undefined
    canonical.push(seg.toLowerCase())
    if (i === segments.length - 1) break
    if (kind === '*') {
      const mapKey = segments.slice(i + 1).join('.').trim()
      if (!mapKey) return undefined
      canonical.push(mapKey)
      break
    }
    if (kind === '') return undefined
    current = kind
  }
  return canonical.join('.')
}

/** Normalizes and de-duplicates a stored override_fields list, keeping order. An
 * entry the model cannot parse is kept verbatim: the API accepted the stored row. */
export function normalizeRuntimeOverrideFields(fields?: readonly string[]): string[] {
  const out: string[] = []
  const seen = new Set<string>()
  for (const raw of fields ?? []) {
    const canonical = normalizeRuntimeOverrideFieldPath(raw) ?? (raw ?? '').trim()
    if (canonical && !seen.has(canonical)) {
      seen.add(canonical)
      out.push(canonical)
    }
  }
  return out
}

function overridePathShape(path: string): OverridePathShape | undefined {
  if (path === 'env') return { kind: 'env' }
  if (path.startsWith('env.')) return { kind: 'env_key', key: path.slice('env.'.length) }
  if (path === 'redaction_rules') return { kind: 'redaction_rules' }
  if (path === 'java_vuser') return { kind: 'java_vuser' }
  if (path.startsWith('java_vuser.')) return { kind: 'java_vuser_field', field: path.slice('java_vuser.'.length) }
  const parts = path.split('.')
  const segments: string[] = []
  let current = 'ScriptConfig'
  for (let i = 0; i < parts.length; i++) {
    const kind = schemaStruct(current)?.get(parts[i])
    if (kind === undefined) return undefined
    segments.push(parts[i])
    if (i === parts.length - 1) {
      if (kind === '*') return { kind: 'map', segments }
      if (kind === '') return { kind: 'leaf', segments }
      return { kind: 'struct', struct: kind, segments }
    }
    if (kind === '*') return { kind: 'map_key', segments: [...segments, parts.slice(i + 1).join('.')] }
    if (kind === '') return undefined
    current = kind
  }
  return undefined
}

/** True when `field` names a single map or env key. A key is opaque (it may hold
 * dots), so it covers only itself (backend runtimeOverridePathIsMapKey). */
export function isMapKeyOverridePath(field: string): boolean {
  const kind = overridePathShape(field)?.kind
  return kind === 'map_key' || kind === 'env_key'
}

/** True when `path` is `field` itself or lies under it, by whole segments: a map
 * key never covers a longer key that starts with it (runtimeOverridePathCovers). */
function findCaseInsensitiveObjectKey(record: Record<string, unknown>, target: string): string | undefined {
  if (Object.prototype.hasOwnProperty.call(record, target)) return target
  const normalized = target.trim().toLowerCase()
  return Object.keys(record).find(k => k.trim().toLowerCase() === normalized)
}

function mergeTransactionSlaTargetValue(below: unknown, overrideVal: unknown): unknown {
  if (!isPlainObject(overrideVal)) return undefined
  const base = isPlainObject(below) ? cloneRuntimeValue(below) as Record<string, unknown> : {}
  const out: Record<string, unknown> = { ...base }
  if (overrideVal.disabled === true) {
    out.disabled = true
  } else {
    delete out.disabled
  }
  if (typeof overrideVal.threshold_ms === 'number' && Number.isFinite(overrideVal.threshold_ms)) {
    out.threshold_ms = overrideVal.threshold_ms
  }
  if (typeof overrideVal.required_met_pct === 'number' && Number.isFinite(overrideVal.required_met_pct)) {
    out.required_met_pct = overrideVal.required_met_pct
  }
  return out
}

function pathCoveredBy(path: string, field: string): boolean {
  if (path === field) return true
  if (path.startsWith('transaction_sla.transactions.') && field.startsWith('transaction_sla.transactions.')) {
    return path.slice('transaction_sla.transactions.'.length).trim().toLowerCase()
      === field.slice('transaction_sla.transactions.'.length).trim().toLowerCase()
  }
  return path.startsWith(`${field}.`) && !isMapKeyOverridePath(field)
}

function fieldsCoverPath(fields: readonly string[], path: string): boolean {
  return fields.some(field => pathCoveredBy(path, field))
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

/** Deep equality of two runtime values (plain objects compared key by key, lists in order). */
export function sameRuntimeValue(left: unknown, right: unknown): boolean {
  if (left === right) return true
  if (Array.isArray(left) || Array.isArray(right)) {
    if (!Array.isArray(left) || !Array.isArray(right) || left.length !== right.length) return false
    return left.every((value, index) => sameRuntimeValue(value, right[index]))
  }
  if (isPlainObject(left) && isPlainObject(right)) {
    const keys = new Set([...Object.keys(left), ...Object.keys(right)])
    for (const key of keys) {
      if (!sameRuntimeValue(left[key], right[key])) return false
    }
    return true
  }
  return false
}

function cloneRuntimeValue<T>(value: T): T {
  // A primitive is immutable: only objects and arrays need a copy.
  return value === null || typeof value !== 'object' ? value : structuredClone(value)
}

/** The wire key of a top-level override section (`browser` paths live in browser_config). */
function sectionWireKey(section: string): string {
  return section === 'browser' ? 'browser_config' : section
}

function wireSegments(shape: OverridePathShape): string[] | undefined {
  switch (shape.kind) {
    case 'struct':
    case 'map':
    case 'map_key':
    case 'leaf':
      return [sectionWireKey(shape.segments[0]), ...shape.segments.slice(1)]
    case 'env':
      return ['env']
    case 'env_key':
      return ['env', shape.key]
    case 'redaction_rules':
      return ['redaction_rules']
    case 'java_vuser':
      return ['java_vuser']
    case 'java_vuser_field':
      return ['java_vuser', shape.field]
  }
}

function readSegments(source: unknown, segments: readonly string[]): unknown {
  let current: unknown = source
  const caseInsensitiveTxKey = segments.length === 3 && segments[0] === 'transaction_sla' && segments[1] === 'transactions'
  for (let i = 0; i < segments.length; i++) {
    const segment = segments[i]
    if (!isPlainObject(current)) return undefined
    if (caseInsensitiveTxKey && i === 2) {
      const matchedKey = findCaseInsensitiveObjectKey(current, segment)
      current = matchedKey !== undefined ? current[matchedKey] : undefined
    } else {
      current = current[segment]
    }
  }
  return current === null ? undefined : current
}

/** Writes `value` at `segments` under `target`, creating plain objects on the way; undefined deletes the leaf. */
export function writeConfigSegments(target: Record<string, unknown>, segments: readonly string[], value: unknown) {
  let current: Record<string, unknown> = target
  for (let i = 0; i < segments.length - 1; i++) {
    const next = current[segments[i]]
    if (!isPlainObject(next)) current[segments[i]] = {}
    current = current[segments[i]] as Record<string, unknown>
  }
  const leaf = segments[segments.length - 1]
  if (value === undefined) delete current[leaf]
  else current[leaf] = cloneRuntimeValue(value)
}

/** The wire-shape segments of a canonical path (`browser.*` lives under
 * browser_config; a map key stays one segment even when it contains dots). */
export function runtimeOverridePathWireSegments(path: string): string[] | undefined {
  const shape = overridePathShape(path)
  return shape ? wireSegments(shape) : undefined
}

/** The map path a map-key override path (`kafka.properties.KEY`) lies in, else undefined. */
export function runtimeOverrideMapParent(path: string): string | undefined {
  const canonical = normalizeRuntimeOverrideFieldPath(path)
  const shape = canonical ? overridePathShape(canonical) : undefined
  if (!canonical || shape?.kind !== 'map_key') return undefined
  const key = shape.segments[shape.segments.length - 1]
  return canonical.slice(0, canonical.length - key.length - 1)
}

/** The keys a row's section holds under a map path (whatever paths it lists). */
export function runtimeRowMapKeys(row: ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride | undefined, mapPath: string): string[] {
  if (!row) return []
  const value = readOverridePath(partialRuntimeState(row).wire, mapPath)
  return isPlainObject(value) ? Object.keys(value) : []
}

function readOverridePath(wire: PartialRuntimeSettingsOverride | undefined, path: string): unknown {
  const shape = overridePathShape(path)
  const segments = shape ? wireSegments(shape) : undefined
  return segments ? readSegments(wire, segments) : undefined
}

function writeOverridePath(wire: PartialRuntimeSettingsOverride, path: string, value: unknown) {
  const shape = overridePathShape(path)
  const segments = shape ? wireSegments(shape) : undefined
  if (!segments) return
  if (segments.length === 3 && segments[0] === 'transaction_sla' && segments[1] === 'transactions') {
    const root = wire as Record<string, unknown>
    const section = root.transaction_sla
    const txMap = isPlainObject(section) && isPlainObject(section.transactions) ? section.transactions : undefined
    if (value === undefined) {
      if (txMap) {
        const normalized = segments[2].trim().toLowerCase()
        for (const k of Object.keys(txMap)) {
          if (k.trim().toLowerCase() === normalized) delete txMap[k]
        }
      }
      return
    }
    const existingKey = txMap ? findCaseInsensitiveObjectKey(txMap, segments[2]) : undefined
    writeConfigSegments(root, [segments[0], segments[1], existingKey ?? segments[2]], value)
    return
  }
  writeConfigSegments(wire as Record<string, unknown>, segments, value)
}

/**
 * The map keys the layers below a row supply at a map path. Splitting a map the
 * row lists whole lists these too (with no value, so they stay cleared), as the
 * backend's overrideFieldPathsExcludingValue does with the target's layers.
 */
export type LowerMapKeys = (mapPath: string) => readonly string[]

/** One level of child paths under `path`, used to split a listed ancestor when one
 * of its descendants is reset (backend overrideFieldPathsExcluding). */
function childOverridePaths(path: string, wire: PartialRuntimeSettingsOverride, lowerMapKeys?: LowerMapKeys): string[] {
  const shape = overridePathShape(path)
  if (!shape) return []
  switch (shape.kind) {
    case 'struct':
      return Array.from(schemaStruct(shape.struct)?.keys() ?? []).map(field => `${path}.${field}`)
    case 'map': {
      const value = readOverridePath(wire, path)
      const keys = new Set(isPlainObject(value) ? Object.keys(value) : [])
      for (const key of lowerMapKeys?.(path) ?? []) keys.add(key)
      return Array.from(keys, key => `${path}.${key}`)
    }
    case 'env':
      return Object.keys(wire.env ?? {}).map(key => `env.${key}`)
    case 'java_vuser': {
      // A listed java_vuser overlays only its set leaves (applyJavaVuserRuntimeOverride),
      // so it splits into those leaves: listing an unset leaf would zero it. With no
      // section at all it zeroes every leaf (applyJavaVuserOverrideField), so all split.
      const java = wire.java_vuser as Record<string, unknown> | undefined
      if (!java) return JAVA_VUSER_OVERRIDE_FIELDS.map(field => `java_vuser.${field}`)
      return JAVA_VUSER_OVERRIDE_FIELDS
        .filter(field => javaVuserLeafSet(java[field]) || (field === 'vusers_per_jvm' && javaVuserClearsPerJVM(java)))
        .map(field => `java_vuser.${field}`)
    }
    default:
      return []
  }
}

/** A Java Env leaf applyJavaVuserRuntimeOverride applies (non-empty string or list,
 * non-nil bool, non-zero count). */
function javaVuserLeafSet(value: unknown): boolean {
  if (value === undefined || value === null) return false
  if (Array.isArray(value)) return value.length > 0
  if (typeof value === 'string') return value !== ''
  if (typeof value === 'number') return value !== 0
  return true
}

/** dsl.JavaVuserSharesJVMs */
function javaVuserSharesJVMs(mode: unknown): boolean {
  return mode === 'shared' || mode === 'threads'
}

/** The section's jvm_sharing leaves shared JVMs without setting its own per-JVM count,
 * which drops the inherited one (applyJavaVuserRuntimeOverride). */
function javaVuserClearsPerJVM(java: Record<string, unknown>): boolean {
  return javaVuserLeafSet(java.jvm_sharing) && !javaVuserSharesJVMs(java.jvm_sharing) && !javaVuserLeafSet(java.vusers_per_jvm)
}

/** The row lists java_vuser.jvm_sharing as a leaf with a non-sharing value and does
 * not list its own per-JVM count, so the lower layers' count is dropped. */
function javaVuserLeafClearsPerJVM(state: PartialRuntimeState): boolean {
  return state.fields.includes('java_vuser.jvm_sharing')
    && !state.fields.some(field => pathCoveredBy('java_vuser.vusers_per_jvm', field))
    && !javaVuserSharesJVMs(readOverridePath(state.wire, 'java_vuser.jvm_sharing'))
}

/** A listed java_vuser section laid over the lower layer's (applyJavaVuserOverrideField). */
function overlayJavaVuserSection(lower: unknown, src: unknown): Record<string, unknown> {
  if (!isPlainObject(src)) return {}
  const out: Record<string, unknown> = isPlainObject(lower) ? cloneRuntimeValue(lower) : {}
  for (const field of JAVA_VUSER_OVERRIDE_FIELDS) {
    if (javaVuserLeafSet(src[field])) out[field] = cloneRuntimeValue(src[field])
  }
  if (javaVuserClearsPerJVM(src)) delete out.vusers_per_jvm
  return out
}

/**
 * What one override row supplies at `path`, given the value below it (`lower`). A path
 * the row lists (or an ancestor of it) is the row's value, except under the two
 * sections the backend overlays: a listed `java_vuser` applies only its set leaves
 * (applyJavaVuserRuntimeOverride), and a listed `env` carrying keys merges them over
 * the lower layers (mergeRuntimeSettingsPartial; an `env` with no keys clears them).
 * A leaf such a section leaves unset is supplied by the layer below.
 */
function layerPathValue(
  state: PartialRuntimeState,
  path: string,
  lower: () => unknown,
  blockBelow?: BlockPresentBelow,
): { supplies: boolean; value?: unknown } {
  const covering = state.fields.filter(field => pathCoveredBy(path, field))
  if (covering.length === 0) {
    // A listed jvm_sharing leaf leaving shared JVMs drops the per-JVM count below it
    // (applyJavaVuserOverrideField / applyJavaVuserRuntimeOverride).
    if (path === 'java_vuser.vusers_per_jvm' && javaVuserLeafClearsPerJVM(state)) return { supplies: true, value: undefined }
    // A map the row edits key by key (`kafka.properties.KEY`): its listed keys are
    // laid over the map below, a key listed with no value removing it, as the
    // backend applies map-key override paths. An env name listed with no value
    // runs empty: the backend sets it to "" rather than removing it.
    const keyFields = state.fields.filter(field => field.startsWith(`${path}.`))
    const envMap = path === 'env'
    if (keyFields.length > 0 && path === 'transaction_sla.transactions') {
      const below = lower()
      const out: Record<string, unknown> = isPlainObject(below) ? cloneRuntimeValue(below) : {}
      for (const field of keyFields) {
        const key = field.slice(path.length + 1).trim()
        const value = readOverridePath(state.wire, field)
        if (!isPlainObject(value)) continue
        const existingKey = findCaseInsensitiveObjectKey(out, key)
        out[existingKey ?? key] = mergeTransactionSlaTargetValue(existingKey ? out[existingKey] : undefined, value)
      }
      return { supplies: true, value: Object.keys(out).length === 0 && !isPlainObject(below) ? undefined : out }
    }
    if (keyFields.length > 0 && (envMap || overridePathShape(path)?.kind === 'map')) {
      const below = lower()
      const out: Record<string, unknown> = isPlainObject(below) ? cloneRuntimeValue(below) : {}
      for (const field of keyFields) {
        const key = field.slice(path.length + 1)
        const value = readOverridePath(state.wire, field)
        if (value === undefined && !envMap) delete out[key]
        else out[key] = cloneRuntimeValue(value ?? '')
      }
      return { supplies: true, value: Object.keys(out).length === 0 && !isPlainObject(below) ? undefined : out }
    }
    return { supplies: false }
  }
  // redact_run_evidence is tri-state: a whole log section that leaves it unset has
  // not stated it, so the layer below keeps supplying it (backend replaceLogSection).
  // Only the leaf listed itself, or an explicit value, overrides it.
  if (covering.every(field => field === 'log')) {
    if (path === 'log.redact_run_evidence' && readOverridePath(state.wire, path) === undefined) return { supplies: false }
    if (path === 'log') {
      const section = cloneRuntimeValue(readOverridePath(state.wire, path))
      const out: Record<string, unknown> = isPlainObject(section) ? section : {}
      if (out.redact_run_evidence === undefined) {
        const below = lower()
        const inherited = isPlainObject(below) ? below.redact_run_evidence : undefined
        if (inherited !== undefined) out.redact_run_evidence = inherited
        else if (!isPlainObject(section)) return { supplies: true, value: section }
      }
      return { supplies: true, value: out }
    }
  }
  const overlay = (field: string) => field === 'java_vuser' || (field === 'env' && nonEmptyRecord(state.wire.env))
  if (covering.some(field => !overlay(field))) {
    if (
      path.startsWith('transaction_sla.transactions.')
      && !covering.includes('transaction_sla')
      && !covering.includes('transaction_sla.transactions')
    ) {
      const overrideVal = readOverridePath(state.wire, path)
      if (!isPlainObject(overrideVal)) return { supplies: false }
      return { supplies: true, value: mergeTransactionSlaTargetValue(lower(), overrideVal) }
    }
    return { supplies: true, value: cloneRuntimeValue(stateListedValue(state, path, blockBelow)) }
  }
  if (path === 'java_vuser') return { supplies: true, value: overlayJavaVuserSection(lower(), state.wire.java_vuser) }
  if (path === 'env') {
    const below = lower()
    return { supplies: true, value: { ...(isPlainObject(below) ? cloneRuntimeValue(below) : {}), ...cloneRuntimeValue(state.wire.env) } }
  }
  if (path.startsWith('env.')) {
    const key = path.slice('env.'.length)
    const env = state.wire.env ?? {}
    return Object.prototype.hasOwnProperty.call(env, key) ? { supplies: true, value: env[key] } : { supplies: false }
  }
  const java = state.wire.java_vuser as Record<string, unknown> | undefined
  if (!java) return { supplies: true, value: undefined }
  const field = path.slice('java_vuser.'.length)
  if (javaVuserLeafSet(java[field])) return { supplies: true, value: cloneRuntimeValue(java[field]) }
  if (field === 'vusers_per_jvm' && javaVuserClearsPerJVM(java)) return { supplies: true, value: undefined }
  return { supplies: false }
}

/** Whether a pointer block (jms.tls, kafka.oauth) exists in the layers below a row. */
type BlockPresentBelow = (block: string) => boolean

/** The plain leaves under pointer blocks, with the blocks on their path (generated by pkg/api TestRuntimeOverrideBlockZeroLeavesFixtureIsFresh). */
const BLOCK_ZERO_LEAVES: Readonly<Record<string, { kind: string; blocks: readonly string[] }>> = RUNTIME_OVERRIDE_BLOCK_ZERO_LEAVES

function blockValuePresent(value: unknown): boolean {
  return value !== undefined && value !== null
}

/**
 * The row's value at a path it covers; a listed plain leaf with no value is the zero
 * the backend applies. Under a pointer block (jms.tls.insecure_skip_verify) that zero
 * applies only when every block on the path exists in the row or a lower layer
 * (applyConfigOverrideField allocates it then); with no block anywhere the leaf
 * stays absent.
 */
function stateListedValue(state: PartialRuntimeState, path: string, blockBelow?: BlockPresentBelow): unknown {
  const value = readOverridePath(state.wire, path)
  if (value !== undefined || !state.fields.includes(path)) return value
  const zero = listedRuntimeOverrideZeroValue(path)
  if (zero !== undefined) return zero
  const blockLeaf = BLOCK_ZERO_LEAVES[path]
  if (!blockLeaf) return undefined
  const present = blockLeaf.blocks.every(block => blockValuePresent(readOverridePath(state.wire, block)) || blockBelow?.(block) === true)
  return present ? zeroLeafValue(blockLeaf.kind) : undefined
}

/**
 * Whether one row decides that a pointer block exists below the rows above it: a row
 * covering the block (or an ancestor) supplies it as carried; a row listing a field
 * inside it allocates it when the row carries it, and otherwise leaves the answer to
 * the layers below (undefined), as applyConfigOverrideField does.
 */
function layerBlockPresence(state: PartialRuntimeState, block: string): boolean | undefined {
  const carried = blockValuePresent(readOverridePath(state.wire, block))
  if (state.fields.some(field => pathCoveredBy(block, field))) return carried
  if (carried && state.fields.some(field => field.startsWith(`${block}.`))) return true
  return undefined
}

function overridePathsExcluding(ancestor: string, excluded: string, wire: PartialRuntimeSettingsOverride, lowerMapKeys?: LowerMapKeys): string[] {
  const out: string[] = []
  for (const child of childOverridePaths(ancestor, wire, lowerMapKeys)) {
    if (child === excluded) continue
    if (pathCoveredBy(excluded, child)) out.push(...overridePathsExcluding(child, excluded, wire, lowerMapKeys))
    else out.push(child)
  }
  return out
}

function hasNonZeroValue(value: unknown): boolean {
  if (value === undefined || value === null || value === '' || value === 0 || value === false) return false
  if (Array.isArray(value)) return value.length > 0
  if (isPlainObject(value)) return Object.values(value).some(hasNonZeroValue)
  return true
}

function nonEmptyRecord(value?: Record<string, unknown> | null): boolean {
  return Boolean(value && Object.keys(value).length > 0)
}

/**
 * legacyRuntimeOverrideFields mirrors effectiveLegacyOverrideFields: the paths a
 * v1 row (no override_fields) effectively overrides. A section beats its compact
 * alias (log over log_level, run_logic over iterations/auto_transactions,
 * browser_config over the compact browser block), exactly as v1 applies them.
 */
export function legacyRuntimeOverrideFields(o?: PartialRuntimeSettingsOverride): string[] {
  if (!o) return []
  const fields: string[] = []
  const present = (value: unknown) => value !== undefined && value !== null
  if (o.base_url) fields.push('base_url')
  if (present(o.results)) fields.push('results')
  if (present(o.websocket)) fields.push('websocket')
  if (present(o.pacing)) fields.push('pacing')
  if (present(o.think_time)) fields.push('think_time')
  if (present(o.error_handling)) fields.push('error_handling')
  if (present(o.log)) fields.push('log')
  else if (o.log_level) fields.push('log.level')
  if (present(o.run_logic)) {
    fields.push('run_logic')
  } else {
    if (o.iterations !== undefined && o.iterations !== null) fields.push('run_logic.iterations')
    if (o.auto_transactions) fields.push('run_logic.auto_transactions')
  }
  if (present(o.http)) fields.push('http')
  if (present(o.soap)) fields.push('soap')
  const web = o.web_runtime
  if (web) {
    if (nonEmptyRecord(web.additional_attributes)) fields.push('web_runtime.additional_attributes')
    if (web.download_filters?.mode || (web.download_filters?.hosts?.length ?? 0) > 0) fields.push('web_runtime.download_filters')
    if ((web.content_checks?.length ?? 0) > 0) fields.push('web_runtime.content_checks')
    if (hasNonZeroValue(web.network_simulation)) fields.push('web_runtime.network_simulation')
    if (hasNonZeroValue(web.streaming)) fields.push('web_runtime.streaming')
    if (web.data_formatting?.auto_detect || (web.data_formatting?.chain?.length ?? 0) > 0) fields.push('web_runtime.data_formatting')
    if ((web.source_ips?.length ?? 0) > 0) fields.push('web_runtime.source_ips')
    if ((web.network_profiles?.length ?? 0) > 0) fields.push('web_runtime.network_profiles')
  }
  if (present(o.browser_emulation)) fields.push('browser_emulation')
  // presentRuntimeProtocolSections: each section the row carries, whole.
  for (const section of RUNTIME_PROTOCOL_OVERRIDE_SECTIONS) {
    if (present(o[section])) fields.push(section)
  }
  if (present(o.browser_config)) {
    fields.push('browser')
  } else if (o.browser) {
    if (o.browser.headless !== undefined && o.browser.headless !== null) fields.push('browser.headless')
    if (o.browser.device_profile) fields.push('browser.device_profile')
    if (o.browser.touch_mode !== undefined && o.browser.touch_mode !== null) fields.push('browser.touch_mode')
    if (o.browser.orientation) fields.push('browser.orientation')
  }
  const java = o.java_vuser
  if (java) {
    if (java.jdk_selection) fields.push('java_vuser.jdk_selection')
    if (java.jdk_home) fields.push('java_vuser.jdk_home')
    if ((java.additional_vm_parameters?.length ?? 0) > 0) fields.push('java_vuser.additional_vm_parameters')
    if ((java.classpath?.length ?? 0) > 0) fields.push('java_vuser.classpath')
    if (java.use_xbootclasspath !== undefined && java.use_xbootclasspath !== null) fields.push('java_vuser.use_xbootclasspath')
    if (java.dedicated_class_loader !== undefined && java.dedicated_class_loader !== null) fields.push('java_vuser.dedicated_class_loader')
    if (java.skip_parameter_evaluation !== undefined && java.skip_parameter_evaluation !== null) fields.push('java_vuser.skip_parameter_evaluation')
    if (java.jvm_sharing) fields.push('java_vuser.jvm_sharing')
    if (java.vusers_per_jvm) fields.push('java_vuser.vusers_per_jvm')
    if (java.startup_timeout_ms) fields.push('java_vuser.startup_timeout_ms')
    if (java.action_timeout_ms) fields.push('java_vuser.action_timeout_ms')
    if (java.param_left_brace) fields.push('java_vuser.param_left_brace')
    if (java.param_right_brace) fields.push('java_vuser.param_right_brace')
  }
  if (nonEmptyRecord(o.env)) fields.push('env')
  if ((o.redaction_rules?.length ?? 0) > 0) fields.push('redaction_rules')
  if (present(o.transaction_sla)) fields.push('transaction_sla')
  return fields
}

function compactBrowserPaths(browser?: RuntimeBrowserSettings): string[] {
  if (!browser) return []
  const paths: string[] = []
  if (browser.headless !== undefined && browser.headless !== null) paths.push('browser.headless')
  if (browser.device_profile) paths.push('browser.device_profile')
  if (browser.touch_mode !== undefined && browser.touch_mode !== null) paths.push('browser.touch_mode')
  if (browser.orientation) paths.push('browser.orientation')
  return paths
}

/** The partial branch of resolveEffectiveOverrideFields for `fields`. */
function resolvePartialOverrideFields(o: PartialRuntimeSettingsOverride, listed?: readonly string[]): string[] {
  // expandWholeRuntimeOverridePaths: `browser` names the full section, so a row
  // carrying only the compact block lists the leaves that block sets.
  const fields = [...new Set(normalizeRuntimeOverrideFields(listed).flatMap(field =>
    field === 'browser' && !o.browser_config && o.browser ? compactBrowserPaths(o.browser) : [field]))]
  if (nonEmptyRecord(o.env) && !fields.some(field => pathCoveredBy(field, 'env'))) fields.push('env')
  if ((o.redaction_rules?.length ?? 0) > 0 && !fields.includes('redaction_rules')) fields.push('redaction_rules')
  // appendImplicitCompactOverrideFields: only the compact iterations alias implies
  // its path; an unlisted run_logic.iterations is not applied.
  if (o.iterations !== undefined && o.iterations !== null
    && !fields.includes('run_logic') && !fields.includes('run_logic.iterations')) {
    fields.push('run_logic.iterations')
  }
  if (o.log_level && !fields.includes('log') && !fields.includes('log.level')) fields.push('log.level')
  if (o.auto_transactions && !fields.includes('run_logic') && !fields.includes('run_logic.auto_transactions')) {
    fields.push('run_logic.auto_transactions')
  }
  if (o.browser && !fields.includes('browser')) {
    // compactBrowserOverridePathsFromOverride reads the compact block (Browser
    // wins over BrowserConfig there).
    for (const path of compactBrowserPaths(o.browser)) {
      if (!fields.includes(path)) fields.push(path)
    }
  }
  return fields
}

/**
 * resolveRuntimeOverrideFields mirrors resolveEffectiveOverrideFields: for a
 * partial row, the normalized list plus what the backend lists implicitly (env
 * and redaction_rules when present, and the compact iterations / log_level /
 * auto_transactions / browser aliases); for a v1 row, the legacy fields.
 */
export function resolveRuntimeOverrideFields(o?: PartialRuntimeSettingsOverride): string[] {
  if (!o) return []
  if (!isPartialRuntimeDraft(o)) return legacyRuntimeOverrideFields(o)
  return resolvePartialOverrideFields(o, o.override_fields)
}

/**
 * True when a row or draft uses partial semantics: it lists override_fields. An
 * empty list is partial only on a row that carries nothing else, which is the
 * dashboard's in-memory "partial, nothing overridden yet" marker (an edited draft
 * whose last override was reset, the New Test "reset everything" row). An empty
 * list beside any section is a v1 row, exactly as the backend reads it
 * (len(OverrideFields) == 0); only a hand-written API row (execution plan
 * entries keep the client's JSON) can carry that shape.
 */
export function isPartialRuntimeDraft(draft?: ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride): boolean {
  const fields = draft?.override_fields
  if (!Array.isArray(fields)) return false
  return fields.length > 0 || !runtimeRowCarriesContent(draft as Record<string, unknown>)
}

function runtimeRowCarriesContent(row: Record<string, unknown>): boolean {
  return Object.entries(row).some(([key, value]) => key !== 'override_fields' && value !== undefined && value !== null && value !== '')
}

/**
 * Every key a stored row can carry. The `satisfies` check stops compiling when
 * a key is added to PartialRuntimeSettingsOverride (or its extension) without
 * an entry here, and the converter round-trip tests walk this list, so a new
 * section cannot be dropped silently by runtimeDraftFromOverride,
 * buildRuntimeSettingsDraft or the payload serializers.
 */
export const RUNTIME_OVERRIDE_ROW_KEYS = Object.keys({
  results: true, iterations: true, pacing: true, think_time: true, browser: true, log_level: true,
  auto_transactions: true, error_handling: true, log: true, run_logic: true, http: true, websocket: true,
  web_runtime: true, browser_config: true, browser_emulation: true, java_vuser: true, base_url: true, env: true,
  redaction_rules: true, transaction_sla: true, override_fields: true, soap: true, kafka: true, jms: true, eventhubs: true, grpc: true,
  database: true, network: true, appium: true, java_http: true,
} satisfies Record<keyof PartialRuntimeSettingsOverride, true>) as Array<keyof PartialRuntimeSettingsOverride>

/** The Go zero kind of each plain override leaf (generated by pkg/api TestRuntimeOverrideZeroLeavesFixtureIsFresh). */
const ZERO_LEAF_KINDS: Readonly<Record<string, string>> = RUNTIME_OVERRIDE_ZERO_LEAVES

function zeroLeafValue(kind: string | undefined): unknown {
  switch (kind) {
    case 'bool':
      return false
    case 'number':
      return 0
    case 'string':
      return ''
    case 'list':
      return []
    case 'map':
      return {}
    default:
      return undefined
  }
}

/**
 * The value a row lists at `path` without carrying one, as the backend applies it:
 * the Go zero value of a plain leaf (0, false, "", an empty list or map), which
 * omitempty drops on store while override_fields keeps the path; "" for a listed
 * env key. A pointer leaf (http.keep_alive, continue_on_error) or a leaf under a
 * pointer block stays undefined: listed with no value it is not set.
 */
export function listedRuntimeOverrideZeroValue(path: string): unknown {
  if (overridePathShape(path)?.kind === 'env_key') return ''
  return zeroLeafValue(ZERO_LEAF_KINDS[path])
}

function materializeListedZeroValues(wire: PartialRuntimeSettingsOverride, fields: readonly string[]) {
  for (const field of fields) {
    if (readOverridePath(wire, field) !== undefined) continue
    const zero = listedRuntimeOverrideZeroValue(field)
    if (zero !== undefined) writeOverridePath(wire, field, zero)
  }
}

/**
 * A partial row with each listed plain leaf it carries no value for set to the
 * zero value the backend applies (listedRuntimeOverrideZeroValue), so an explicit
 * 0, false or empty override reads back as itself after a save and reload. A v1
 * row is returned unchanged: without override_fields an absent value overrides
 * nothing.
 */
export function withListedZeroValues<T extends PartialRuntimeSettingsOverride | ScenarioRuntimeSettingsDraft>(row: T): T {
  if (!isPartialRuntimeDraft(row)) return row
  const fields = normalizeRuntimeOverrideFields(row.override_fields)
  if (!fields.some(field => readOverridePath(row as PartialRuntimeSettingsOverride, field) === undefined
    && listedRuntimeOverrideZeroValue(field) !== undefined)) {
    return row
  }
  const out = cloneRuntimeValue(row)
  materializeListedZeroValues(out as PartialRuntimeSettingsOverride, fields)
  return out
}

function compactBrowserFill(target: NonNullable<PartialRuntimeSettingsOverride['browser_config']>, compact?: RuntimeBrowserSettings) {
  if (!compact) return
  if (target.headless === undefined && compact.headless !== undefined) target.headless = compact.headless
  if (!target.device_profile && compact.device_profile) target.device_profile = compact.device_profile
  if (target.touch_mode === undefined && compact.touch_mode !== undefined) target.touch_mode = compact.touch_mode
  if (!target.orientation && compact.orientation) target.orientation = compact.orientation
}

/**
 * The canonical (alias-free) override a partial draft describes. Mirrors
 * overrideToScriptConfig: a compact alias fills its section's zero value
 * (iterations, log level, auto transactions, the compact browser block), and
 * the flat error-handling controls win over the error_handling section.
 */
function canonicalPartialOverride(draft: ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride): PartialRuntimeSettingsOverride {
  const source = draft as ScenarioRuntimeSettingsDraft
  const out: PartialRuntimeSettingsOverride = {}
  const copy = <K extends keyof PartialRuntimeSettingsOverride>(key: K, value: PartialRuntimeSettingsOverride[K] | null | undefined) => {
    if (value !== undefined && value !== null) out[key] = cloneRuntimeValue(value) as PartialRuntimeSettingsOverride[K]
  }
  copy('base_url', source.base_url || undefined)
  copy('results', source.results)
  copy('websocket', source.websocket)
  copy('pacing', source.pacing)
  copy('think_time', source.think_time)
  copy('error_handling', errorHandlingFromDraft(source) ?? (source.error_handling ? {} : undefined))
  copy('http', source.http)
  copy('web_runtime', source.web_runtime)
  copy('soap', source.soap)
  for (const section of RUNTIME_PROTOCOL_OVERRIDE_SECTIONS) copy(section, source[section])
  copy('browser_emulation', source.browser_emulation)
  copy('java_vuser', source.java_vuser)
  copy('env', source.env)
  copy('redaction_rules', source.redaction_rules)
  copy('transaction_sla', source.transaction_sla)
  const runLogic = source.run_logic ? cloneRuntimeValue(source.run_logic) : undefined
  if (source.iterations !== undefined && source.iterations !== null && !runLogic?.iterations) {
    out.run_logic = { ...runLogic, iterations: source.iterations }
  } else if (runLogic) {
    out.run_logic = runLogic
  }
  if (source.auto_transactions && !out.run_logic?.auto_transactions) {
    out.run_logic = { ...out.run_logic, auto_transactions: source.auto_transactions }
  }
  const log = source.log ? cloneRuntimeValue(source.log) : undefined
  if (source.log_level && !log?.level) out.log = { ...log, level: source.log_level }
  else if (log) out.log = log
  if (source.browser_config || source.browser) {
    const browser = cloneRuntimeValue(source.browser_config) ?? {}
    compactBrowserFill(browser, source.browser)
    out.browser_config = browser
  }
  return out
}

/** The canonical override a v1 row applies: its sections, with each compact
 * alias folded into its section only when that section is absent (v1 lets the
 * section win). */
function canonicalLegacyOverride(legacy?: PartialRuntimeSettingsOverride): PartialRuntimeSettingsOverride {
  if (!legacy) return {}
  const out = cloneRuntimeValue(legacy)
  delete out.override_fields
  if (out.run_logic == null) {
    const runLogic: NonNullable<PartialRuntimeSettingsOverride['run_logic']> = {}
    if (out.iterations !== undefined && out.iterations !== null) runLogic.iterations = out.iterations
    if (out.auto_transactions) runLogic.auto_transactions = out.auto_transactions
    if (Object.keys(runLogic).length > 0) out.run_logic = runLogic
  }
  delete out.iterations
  delete out.auto_transactions
  if (out.log == null && out.log_level) out.log = { level: out.log_level }
  delete out.log_level
  if (out.browser_config == null && out.browser) {
    const browser: NonNullable<PartialRuntimeSettingsOverride['browser_config']> = {}
    compactBrowserFill(browser, out.browser)
    out.browser_config = browser
  }
  delete out.browser
  if (out.pacing === null) delete out.pacing
  if (out.think_time === null) delete out.think_time
  if (out.error_handling === null) delete out.error_handling
  return out
}

interface PartialRuntimeState {
  wire: PartialRuntimeSettingsOverride
  fields: string[]
}

/** The canonical override and effective field list of a draft (or stored row),
 * converting a v1 row without changing what it applies. */
function partialRuntimeState(draft?: ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride): PartialRuntimeState {
  if (!draft) return { wire: {}, fields: [] }
  if (isPartialRuntimeDraft(draft)) {
    // The implicit fields come from the draft as stored (its compact aliases), so
    // a stored partial row reads exactly as resolveEffectiveOverrideFields reads it.
    return {
      wire: canonicalPartialOverride(draft),
      fields: resolvePartialOverrideFields(draft as PartialRuntimeSettingsOverride, draft.override_fields),
    }
  }
  // The row a v1 draft (or stored v1 row) applies is its v1 request body, which keeps every
  // non-nil section the backend (effectiveLegacyOverrideFields) applies whole, `{}` included,
  // matching resolveRuntimeRowsValue. A null section is the run-only tombstone.
  const legacy = legacyRuntimeOverridePayload(draft as ScenarioRuntimeSettingsDraft)
  return { wire: canonicalLegacyOverride(legacy), fields: legacyRuntimeOverrideFields(legacy) }
}

/**
 * A draft (or stored row) read once for many effectiveRuntimeValue,
 * overlayRuntimeOverrideSection, effectiveRuntimeSection and runtimeSectionSource
 * calls: its canonical wire and field list are built here, not per call. Only for
 * callers that do not change the draft while reading (one editor render).
 */
export interface PreparedRuntimeLayer {
  readonly preparedLayer: true
  readonly state: PartialRuntimeState
}

/** A runtime override layer as the read-only resolvers take it: the draft or row
 * itself, or the same draft prepared once (prepareRuntimeLayer). */
export type RuntimeLayerInput = ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride | PreparedRuntimeLayer

export function prepareRuntimeLayer(draft?: RuntimeLayerInput | null): PreparedRuntimeLayer | undefined {
  if (!draft) return undefined
  if (isPreparedRuntimeLayer(draft)) return draft
  return { preparedLayer: true, state: partialRuntimeState(draft) }
}

function isPreparedRuntimeLayer(layer: RuntimeLayerInput): layer is PreparedRuntimeLayer {
  return (layer as PreparedRuntimeLayer).preparedLayer === true
}

function runtimeLayerState(layer?: RuntimeLayerInput): PartialRuntimeState {
  if (layer && isPreparedRuntimeLayer(layer)) return layer.state
  return partialRuntimeState(layer)
}

/** Whether a layer lists `path`, an ancestor of it, or a field inside it. */
function stateOverridesPath(state: PartialRuntimeState, path: string): boolean {
  const canonical = normalizeRuntimeOverrideFieldPath(path) ?? path
  return state.fields.some(field => pathCoveredBy(canonical, field) || pathCoveredBy(field, canonical))
}

/**
 * runtimeOverrideRowFromDraft is the stored row a draft describes, in the wire shape
 * the backend applies: a partial draft's listed paths (override_fields), or a v1
 * draft's v1 row with every whole section it carries (an untyped pacing, `{}`
 * think_time or error_handling included). Use it, not overrideFromRuntimeDraft,
 * wherever a draft is laid over lower layers, so every surface reads the row the
 * way partialRuntimeState does.
 */
export function runtimeOverrideRowFromDraft(draft?: ScenarioRuntimeSettingsDraft): PartialRuntimeSettingsOverride | undefined {
  if (!draft) return undefined
  if (isPartialRuntimeDraft(draft)) return partialRuntimeOverrideFromDraft(draft)
  return legacyRuntimeOverridePayload(draft)
}

/**
 * projectRuntimeOverride keeps only what the listed paths apply, as
 * mergeRuntimeSettingsPartial(nil, row) does before the backend stores or seals
 * a partial row. Values at unlisted paths are never applied, so they are not
 * sent. A masked secret ("[REDACTED]") at a listed path is sent unchanged, so
 * the backend's reconcile restores the stored value.
 */
function projectRuntimeOverride(wire: PartialRuntimeSettingsOverride, fields: readonly string[]): PartialRuntimeSettingsOverride {
  const out: PartialRuntimeSettingsOverride = {}
  for (const path of fields) {
    if (path === 'env' || path.startsWith('env.') || path === 'redaction_rules') continue
    const value = readOverridePath(wire, path)
    if (value !== undefined) {
      if (path.startsWith('transaction_sla.transactions.')) {
        const txMap = wire.transaction_sla?.transactions as Record<string, unknown> | undefined
        const rawKey = path.slice('transaction_sla.transactions.'.length).trim()
        const matchedKey = txMap ? findCaseInsensitiveObjectKey(txMap, rawKey) : undefined
        writeOverridePath(out, `transaction_sla.transactions.${matchedKey ?? rawKey}`, value)
      } else {
        writeOverridePath(out, path, value)
      }
    }
  }
  const envKeys = fields.filter(field => field.startsWith('env.')).map(field => field.slice('env.'.length))
  if (wire.env && Object.keys(wire.env).length > 0) {
    if (fields.includes('env') || envKeys.length === 0) {
      out.env = { ...wire.env }
    } else {
      const env: Record<string, string> = {}
      for (const key of envKeys) env[key] = wire.env[key] ?? ''
      out.env = env
    }
  } else if (envKeys.length > 0 && !fields.includes('env')) {
    // A listed env key carries its value; with none it is the empty string the
    // backend applies, which the API requires to be sent (requireListedRuntimeOverrideEnvValues).
    out.env = Object.fromEntries(envKeys.map(key => [key, '']))
  }
  if ((wire.redaction_rules?.length ?? 0) > 0) out.redaction_rules = cloneRuntimeValue(wire.redaction_rules)
  return out
}

/** The partial override row (wire shape) a partial draft describes. */
export function partialRuntimeOverrideFromDraft(draft?: ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride): PartialRuntimeSettingsOverride | undefined {
  if (!draft) return undefined
  const { wire, fields } = partialRuntimeState(draft)
  const projected = projectRuntimeOverride(wire, fields)
  if (fields.length > 0) return { ...projected, override_fields: fields }
  return Object.keys(projected).length > 0 ? projected : undefined
}

function draftFromPartialState(state: PartialRuntimeState): ScenarioRuntimeSettingsDraft {
  const projected = projectRuntimeOverride(state.wire, state.fields)
  return draftFromOverrideRow({ ...projected, override_fields: [...state.fields] })
}

/**
 * upgradeRuntimeDraftToPartial converts a v1 draft to a partial one that
 * applies exactly what the v1 row applied: every path it effectively overrides
 * is listed (a section beats its compact alias, as dropV1ShadowedRuntimeAliases
 * keeps it). A partial draft is returned unchanged.
 */
export function upgradeRuntimeDraftToPartial(draft?: ScenarioRuntimeSettingsDraft): ScenarioRuntimeSettingsDraft {
  if (draft && isPartialRuntimeDraft(draft)) return draft
  return draftFromPartialState(partialRuntimeState(draft))
}

/** A control wired to a path the API rejects edits nothing; say so while developing. */
function warnRejectedOverridePath(path: string) {
  if ((import.meta as ImportMeta & { env?: { DEV?: boolean } }).env?.DEV) {
    console.warn(`runtime override path ${JSON.stringify(path)} is not an override_fields path; the edit was ignored`)
  }
}

/**
 * Splits an env the row lists whole into one path per name before one name is
 * set or cleared, so the edit changes that name alone. A whole env with names
 * overlays them on the layers below: it splits into the row's own names. A
 * whole env with none clears every inherited name: it splits into the names
 * the layers below supply (lowerMapKeys), each listed with no value, so they
 * stay cleared. Without lowerMapKeys that row is left whole.
 */
function splitWholeEnv(state: PartialRuntimeState, path: string, lowerMapKeys?: LowerMapKeys) {
  if (!path.startsWith('env.') || !state.fields.includes('env')) return
  const own = Object.keys(state.wire.env ?? {})
  if (own.length === 0 && !lowerMapKeys) return
  const names = own.length > 0 ? own : [...(lowerMapKeys?.('env') ?? [])]
  state.fields = [...state.fields.filter(field => field !== 'env'), ...names.map(name => `env.${name}`)]
}

function setStateField(state: PartialRuntimeState, path: string, value: unknown, lowerMapKeys?: LowerMapKeys) {
  splitWholeEnv(state, path, lowerMapKeys)
  writeOverridePath(state.wire, path, value)
  if (!fieldsCoverPath(state.fields, path)) {
    state.fields = [...state.fields.filter(field => !pathCoveredBy(field, path)), path]
  }
  if (path === 'java_vuser.jvm_sharing' && value !== 'shared' && value !== 'threads'
    && fieldsCoverPath(state.fields, 'java_vuser.vusers_per_jvm')) {
    // Mirrors applyJavaVuserOverrideField: leaving shared JVMs drops the per-JVM count.
    writeOverridePath(state.wire, 'java_vuser.vusers_per_jvm', undefined)
  }
}

function resetStateField(state: PartialRuntimeState, path: string, lowerMapKeys?: LowerMapKeys) {
  let fields = state.fields.filter(field => !pathCoveredBy(field, path))
  for (;;) {
    const ancestor = fields.find(field => field !== path && pathCoveredBy(path, field))
    if (!ancestor) break
    fields = [...fields.filter(field => field !== ancestor), ...overridePathsExcluding(ancestor, path, state.wire, lowerMapKeys)]
  }
  state.fields = fields
  writeOverridePath(state.wire, path, undefined)
}

/**
 * setOverrideField overrides one path with an explicit value (including
 * false, 0 and ""); `undefined` overrides it to empty, which the backend
 * applies as the zero value (a pointer leaf: not set). Under a row that lists
 * java_vuser whole, which overlays its set leaves, `undefined` is not a
 * supported value for a leaf (the lower layer's value would show through):
 * use resetOverrideField. An env listed whole is split into one path per name
 * first (splitWholeEnv; `lowerMapKeys` names the env names the layers below
 * supply), so `undefined` at env.NAME removes that name for this layer. A v1
 * draft is converted first. A path the API would reject leaves the draft
 * unchanged.
 */
export function setOverrideField(
  draft: ScenarioRuntimeSettingsDraft | undefined,
  path: string,
  value: unknown,
  options?: { lowerMapKeys?: LowerMapKeys },
): ScenarioRuntimeSettingsDraft {
  const canonical = normalizeRuntimeOverrideFieldPath(path)
  if (!canonical) {
    warnRejectedOverridePath(path)
    return draft ?? { ...EMPTY_RUNTIME_DRAFT }
  }
  const state = partialRuntimeState(draft)
  setStateField(state, canonical, value, options?.lowerMapKeys)
  return draftFromPartialState(state)
}

/**
 * resetOverrideField returns one path to its inherited value: the path (and
 * anything under it) leaves override_fields and the draft, every other
 * overridden field stays, and a listed ancestor is split into its remaining
 * children (overrideFieldPathsExcluding) so siblings keep their override.
 * `lowerMapKeys` names the keys the layers below supply under a map the row
 * lists whole, so splitting it keeps them cleared.
 */
export function resetOverrideField(
  draft: ScenarioRuntimeSettingsDraft | undefined,
  path: string,
  options?: { lowerMapKeys?: LowerMapKeys },
): ScenarioRuntimeSettingsDraft {
  const canonical = normalizeRuntimeOverrideFieldPath(path)
  if (!canonical) {
    // A stored entry this version cannot parse (a row from a newer build, or
    // a field a later release renamed) is removed by its raw text, so the
    // layer can be saved again.
    if (draft && unrecognizedRuntimeOverrideFields(draft).includes(path.trim())) {
      return withoutUnrecognizedOverrideField(draft, path.trim())
    }
    warnRejectedOverridePath(path)
    return draft ?? { ...EMPTY_RUNTIME_DRAFT }
  }
  const state = partialRuntimeState(draft)
  resetStateField(state, canonical, options?.lowerMapKeys)
  return draftFromPartialState(state)
}

/**
 * The override_fields entries of a draft or stored row this version cannot
 * parse, as stored. The API refuses to save or run a row that lists one, so
 * the editor offers to remove them (resetOverrideField).
 */
export function unrecognizedRuntimeOverrideFields(draft?: ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride): string[] {
  const out: string[] = []
  for (const raw of draft?.override_fields ?? []) {
    const trimmed = (raw ?? '').trim()
    if (trimmed && !normalizeRuntimeOverrideFieldPath(trimmed) && !out.includes(trimmed)) out.push(trimmed)
  }
  return out
}

/** Drops an unparseable override_fields entry and any value stored at its dotted path. */
function withoutUnrecognizedOverrideField(draft: ScenarioRuntimeSettingsDraft, raw: string): ScenarioRuntimeSettingsDraft {
  const next = cloneRuntimeValue(draft) as ScenarioRuntimeSettingsDraft
  next.override_fields = (draft.override_fields ?? []).filter(field => (field ?? '').trim() !== raw)
  const segments = raw.split('.')
  let node: unknown = next
  for (let i = 0; i < segments.length - 1; i++) {
    if (!isPlainObject(node)) return next
    node = (node as Record<string, unknown>)[segments[i]]
  }
  if (isPlainObject(node)) delete (node as Record<string, unknown>)[segments[segments.length - 1]]
  return next
}

/** The paths a draft or stored row effectively overrides. */
export function runtimeOverrideFieldPaths(draft?: ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride): string[] {
  return partialRuntimeState(draft).fields
}

/** True when the draft overrides `path`, through the path itself, an ancestor
 * section, or (for a section path) any field inside it. */
export function isFieldOverridden(draft: ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride | undefined, path: string): boolean {
  return prepareRuntimeOverrideReader(draft).isOverridden(path)
}

/** The value a draft holds at `path` (undefined when it does not override it). */
export function overrideFieldValue(draft: ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride | undefined, path: string): unknown {
  return prepareRuntimeOverrideReader(draft).value(path)
}

/**
 * A draft (or stored row) read once for many isFieldOverridden /
 * overrideFieldValue / runtimeOverrideFieldPaths queries: its canonical wire
 * and field list are built here, not per query. Only for callers that do not
 * change the draft while reading (one editor render).
 */
export interface RuntimeOverrideReader {
  readonly fields: readonly string[]
  isOverridden: (path: string) => boolean
  value: (path: string) => unknown
}

export function prepareRuntimeOverrideReader(draft?: RuntimeLayerInput): RuntimeOverrideReader {
  const state = runtimeLayerState(draft)
  const fields: readonly string[] = [...state.fields]
  return {
    fields,
    isOverridden: path => stateOverridesPath(state, path),
    value: path => {
      const canonical = normalizeRuntimeOverrideFieldPath(path) ?? path
      if (!fieldsCoverPath(state.fields, canonical)) return undefined
      return cloneRuntimeValue(stateListedValue(state, canonical))
    },
  }
}

/** Leaf entries of a nested patch under `base`, recursing only into struct fields
 * (maps and lists are whole leaves). */
function flattenOverridePatch(base: string, patch: unknown, out: Array<[string, unknown]>) {
  const shape = overridePathShape(base)
  const recurse = isPlainObject(patch) && (shape?.kind === 'struct' || shape?.kind === 'java_vuser')
  if (!recurse) {
    out.push([base, patch])
    return
  }
  for (const [key, value] of Object.entries(patch as Record<string, unknown>)) {
    flattenOverridePatch(`${base}.${key}`, value, out)
  }
}

/**
 * applyRuntimeOverrideEdit applies a control's patch to the section at `base`:
 * each leaf the patch names is overridden with its value, and a leaf set to
 * `undefined` is reset to inherited. Leaves the patch does not name are left
 * alone, so editing one HTTP timeout never pins the rest of the section.
 */
export function applyRuntimeOverrideEdit(
  draft: ScenarioRuntimeSettingsDraft | undefined,
  base: string,
  patch: Record<string, unknown>,
): ScenarioRuntimeSettingsDraft {
  const root = normalizeRuntimeOverrideFieldPath(base)
  if (!root) {
    warnRejectedOverridePath(base)
    return draft ?? { ...EMPTY_RUNTIME_DRAFT }
  }
  const entries: Array<[string, unknown]> = []
  flattenOverridePatch(root, patch, entries)
  const state = partialRuntimeState(draft)
  for (const [path, value] of entries) {
    const canonical = normalizeRuntimeOverrideFieldPath(path)
    if (!canonical) {
      warnRejectedOverridePath(path)
      continue
    }
    if (value === undefined) resetStateField(state, canonical)
    else setStateField(state, canonical, value)
  }
  return draftFromPartialState(state)
}

function flattenOverrideValue(base: string, value: unknown, out: Map<string, unknown>) {
  const shape = overridePathShape(base)
  if (isPlainObject(value) && (shape?.kind === 'struct' || shape?.kind === 'java_vuser')) {
    for (const [key, child] of Object.entries(value)) flattenOverrideValue(`${base}.${key}`, child, out)
    return
  }
  out.set(base, value)
}

/**
 * applyRuntimeOverrideDiff compares a section before and after an editor
 * replaced it wholesale and lists only the leaves that changed: a changed leaf
 * is overridden, a removed one is reset to inherited.
 */
export function applyRuntimeOverrideDiff(
  draft: ScenarioRuntimeSettingsDraft | undefined,
  base: string,
  before: unknown,
  after: unknown,
): ScenarioRuntimeSettingsDraft {
  const root = normalizeRuntimeOverrideFieldPath(base)
  if (!root) return draft ?? { ...EMPTY_RUNTIME_DRAFT }
  const beforeLeaves = new Map<string, unknown>()
  const afterLeaves = new Map<string, unknown>()
  flattenOverrideValue(root, before, beforeLeaves)
  flattenOverrideValue(root, after, afterLeaves)
  const state = partialRuntimeState(draft)
  let changed = false
  for (const path of new Set([...beforeLeaves.keys(), ...afterLeaves.keys()])) {
    const next = afterLeaves.get(path)
    if (sameRuntimeValue(beforeLeaves.get(path), next)) continue
    const canonical = normalizeRuntimeOverrideFieldPath(path)
    if (!canonical) continue
    changed = true
    if (next === undefined) resetStateField(state, canonical)
    else setStateField(state, canonical, next)
  }
  return changed ? draftFromPartialState(state) : (draft ?? { ...EMPTY_RUNTIME_DRAFT })
}

/** The leaf paths a row's value at `path` holds: struct and java_vuser fields and
 * map (env) keys, descended; `path` itself when it holds none. */
function overrideLeafPaths(path: string, value: unknown, out: Set<string>) {
  const kind = overridePathShape(path)?.kind
  const descend = isPlainObject(value) && Object.keys(value).length > 0
    && (kind === 'struct' || kind === 'java_vuser' || kind === 'map' || kind === 'env')
  if (!descend) {
    out.add(path)
    return
  }
  for (const [key, child] of Object.entries(value)) overrideLeafPaths(`${path}.${key}`, child, out)
}

/** An empty listed value: the zero value the backend applies to a listed leaf
 * with no value ("", 0, an empty list or map). false is kept apart: a pointer
 * flag listed false is not the same as one listed unset. */
function emptyListedLeafValue(value: unknown): boolean {
  if (value === undefined || value === null || value === '' || value === 0) return true
  if (Array.isArray(value)) return value.length === 0
  return isPlainObject(value) && Object.keys(value).length === 0
}

/** Two values a row lists at one leaf apply alike (an unset leaf of a section
 * listed whole and the same leaf listed alone with its zero value included). */
function sameListedLeafValue(left: unknown, right: unknown): boolean {
  return sameRuntimeValue(left, right) || (emptyListedLeafValue(left) && emptyListedLeafValue(right))
}

/**
 * runtimeOverrideLeafEdits lists what `edited` changed against `baseline`
 * (the row it was opened on), leaf by leaf: a leaf the edit supplies with a
 * new value is set, a leaf only the baseline supplied is reset. A section or
 * map listed whole is compared by its leaves and keys, so writing the edits
 * onto a newer row never replaces that row's untouched sibling leaves.
 */
export function runtimeOverrideLeafEdits(
  baseline: ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride | undefined,
  edited: ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride | undefined,
): { set: Array<[string, unknown]>; reset: string[] } {
  const before = partialRuntimeState(baseline)
  const after = partialRuntimeState(edited)
  const nothingBelow = () => undefined
  const candidates = new Set<string>()
  for (const state of [before, after]) {
    for (const field of state.fields) overrideLeafPaths(field, layerPathValue(state, field, nothingBelow).value, candidates)
  }
  // The finest paths only: a whole section on one side is compared through the other side's leaves.
  const leaves = [...candidates].filter(path => ![...candidates].some(other => other !== path && pathCoveredBy(other, path)))
  const set: Array<[string, unknown]> = []
  const reset: string[] = []
  for (const path of leaves.sort()) {
    const from = layerPathValue(before, path, nothingBelow)
    const to = layerPathValue(after, path, nothingBelow)
    if (to.supplies) {
      if (!from.supplies || !sameListedLeafValue(from.value, to.value)) set.push([path, cloneRuntimeValue(to.value)])
    } else if (from.supplies) {
      reset.push(path)
    }
  }
  return { set, reset }
}

/**
 * overlayRuntimeOverrideSection resolves the effective value of one section for
 * display: the inherited section with each path the draft overrides inside it
 * laid over (a whole-section override replaces it, as v1 does; a listed java_vuser
 * or keyed env overlays it instead, as the backend applies them).
 */
export function overlayRuntimeOverrideSection<T>(
  inherited: T | undefined,
  draft: RuntimeLayerInput | undefined,
  section: string,
): T | undefined {
  const root = normalizeRuntimeOverrideFieldPath(section) ?? section
  const state = runtimeLayerState(draft)
  const { wire, fields } = state
  if (fields.some(field => pathCoveredBy(root, field))) {
    const supplied = layerPathValue(state, root, () => inherited)
    if (!supplied.supplies) return cloneRuntimeValue(inherited)
    return supplied.value as T | undefined ?? ({} as T)
  }
  const inside = fields.filter(field => field.startsWith(`${root}.`))
  if (inside.length === 0) return cloneRuntimeValue(inherited)
  const result: Record<string, unknown> = isPlainObject(inherited) ? cloneRuntimeValue(inherited) as Record<string, unknown> : {}
  for (const field of inside) {
    const shape = overridePathShape(field)
    const rootShape = overridePathShape(root)
    const fieldSegments = shape ? wireSegments(shape) : undefined
    const rootSegments = rootShape ? wireSegments(rootShape) : undefined
    if (!fieldSegments || !rootSegments) continue
    if (root === 'transaction_sla' && field.startsWith('transaction_sla.transactions.')) {
      const overrideVal = readOverridePath(wire, field)
      if (!isPlainObject(overrideVal)) continue
      const txKey = field.slice('transaction_sla.transactions.'.length).trim()
      const currentMap = isPlainObject(result.transactions) ? result.transactions : {}
      const existingKey = findCaseInsensitiveObjectKey(currentMap, txKey)
      const mergedTarget = mergeTransactionSlaTargetValue(existingKey ? currentMap[existingKey] : undefined, overrideVal)
      writeConfigSegments(result, ['transactions', existingKey ?? txKey], mergedTarget)
      continue
    }
    // A prepared layer's wire is shared across reads: never hand out its objects.
    writeConfigSegments(result, fieldSegments.slice(rootSegments.length), cloneRuntimeValue(readOverridePath(wire, field)))
  }
  if (root === 'java_vuser' && javaVuserLeafClearsPerJVM(state)) delete result.vusers_per_jvm
  return result as T
}

/** Which layer a runtime value resolves to; see RuntimeValueProvenance. */
export type RuntimeOverrideProvenance = 'group_override' | 'scenario_default' | 'script' | 'engine_default'

export interface RuntimeOverrideLayers {
  group?: RuntimeLayerInput
  scenario?: RuntimeLayerInput
  script?: ScriptConfig
  engine?: ScriptConfig
}

function readScriptConfigPath(config: ScriptConfig | undefined, path: string): unknown {
  if (!config) return undefined
  const shape = overridePathShape(path)
  if (!shape) return undefined
  switch (shape.kind) {
    case 'struct':
    case 'map':
    case 'map_key':
    case 'leaf':
      return readSegments(config, shape.segments)
    case 'java_vuser':
      return readSegments(config, ['java_vuser'])
    case 'java_vuser_field':
      return readSegments(config, ['java_vuser', shape.field])
    default:
      return undefined
  }
}

/**
 * effectiveRuntimeValue resolves one path through the layers execution uses —
 * group override, then scenario default, then the script, then the engine
 * default — and reports which layer supplied it. An override layer supplies a
 * path it lists even when its value is empty (an explicit clear).
 */
export function effectiveRuntimeValue(path: string, layers: RuntimeOverrideLayers): { value: unknown; provenance: RuntimeOverrideProvenance } {
  const canonical = normalizeRuntimeOverrideFieldPath(path) ?? path
  // Each layer is read once per call (and not at all when already prepared).
  const rows = [
    [prepareRuntimeLayer(layers.group), 'group_override'],
    [prepareRuntimeLayer(layers.scenario), 'scenario_default'],
  ] as const
  const blockFrom = (start: number): BlockPresentBelow => block => {
    for (let index = start; index < rows.length; index++) {
      const layer = rows[index][0]
      const decided = layer ? layerBlockPresence(layer.state, block) : undefined
      if (decided !== undefined) return decided
    }
    return blockValuePresent(readScriptConfigPath(layers.script, block)) || blockValuePresent(readScriptConfigPath(layers.engine, block))
  }
  const resolveFrom = (start: number): { value: unknown; provenance: RuntimeOverrideProvenance } => {
    for (let index = start; index < rows.length; index++) {
      const [layer, provenance] = rows[index]
      if (!layer) continue
      const supplied = layerPathValue(layer.state, canonical, () => resolveFrom(index + 1).value, blockFrom(index + 1))
      if (supplied.supplies) return { value: supplied.value, provenance }
    }
    const scriptValue = readScriptConfigPath(layers.script, canonical)
    if (scriptValue !== undefined) return { value: cloneRuntimeValue(scriptValue), provenance: 'script' }
    return { value: cloneRuntimeValue(readScriptConfigPath(layers.engine, canonical)), provenance: 'engine_default' }
  }
  return resolveFrom(0)
}

/**
 * True when the row lists `path` itself or an ancestor of it, so the row (not a
 * lower layer) supplies the value at `path`. Unlike isFieldOverridden, a row that
 * lists only fields INSIDE `path` does not cover it. A v1 row covers every path in
 * a section it carries (whole-section semantics).
 */
export function runtimeRowCoversPath(row: RuntimeLayerInput | undefined, path: string): boolean {
  if (!row) return false
  const canonical = normalizeRuntimeOverrideFieldPath(path) ?? path
  return fieldsCoverPath(runtimeLayerState(row).fields, canonical)
}

/**
 * resolveRuntimeRowsValue reads one path through stored override rows ordered
 * highest first (group, then scenario/run) the way the backend applies them:
 * a partial row supplies only the paths it lists (an ancestor included), and a v1
 * wire row supplies every path inside a section it carries — even `{}`, which the
 * API transmits as a non-nil section applied whole. Returns the index of the row
 * that supplies the path (its value may be empty: an explicit clear, or a v1
 * section omitting the field) or -1 when no row lists it and the script applies.
 * A listed java_vuser, and a listed env carrying keys, overlay the rows below them
 * (layerPathValue): a leaf they leave unset resolves through the lower rows.
 */
type RuntimeRowStack = ReadonlyArray<ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride | undefined | null>

/**
 * Rows read once for many resolveRuntimeRowsValue calls: each row's canonical wire
 * and field list are built here, not per path. Only for callers that do not change
 * the rows while reading (the read-only effective summary).
 */
export interface PreparedRuntimeRows {
  readonly prepared: true
  readonly states: ReadonlyArray<PartialRuntimeState | undefined>
}

export function prepareRuntimeRows(rows: RuntimeRowStack): PreparedRuntimeRows {
  return {
    prepared: true,
    states: rows.map(row => {
      if (!row) return undefined
      const legacy = row as PartialRuntimeSettingsOverride
      return isPartialRuntimeDraft(row)
        ? partialRuntimeState(row)
        : { wire: canonicalLegacyOverride(legacy), fields: legacyRuntimeOverrideFields(legacy) } satisfies PartialRuntimeState
    }),
  }
}

function isPreparedRuntimeRows(rows: RuntimeRowStack | PreparedRuntimeRows): rows is PreparedRuntimeRows {
  return (rows as PreparedRuntimeRows).prepared === true
}

export function resolveRuntimeRowsValue(
  path: string,
  rows: RuntimeRowStack | PreparedRuntimeRows,
  base?: ScriptConfig,
): { index: number; value: unknown } {
  const canonical = normalizeRuntimeOverrideFieldPath(path) ?? path
  const states = (isPreparedRuntimeRows(rows) ? rows : prepareRuntimeRows(rows)).states
  const blockFrom = (start: number): BlockPresentBelow => block => {
    for (let index = start; index < states.length; index++) {
      const state = states[index]
      const decided = state ? layerBlockPresence(state, block) : undefined
      if (decided !== undefined) return decided
    }
    return blockValuePresent(readScriptConfigPath(base, block))
  }
  const resolveFrom = (start: number): { index: number; value: unknown } => {
    for (let index = start; index < states.length; index++) {
      const state = states[index]
      if (!state) continue
      const supplied = layerPathValue(
        state,
        canonical,
        () => {
          const below = resolveFrom(index + 1)
          return below.index >= 0 ? below.value : readScriptConfigPath(base, canonical)
        },
        blockFrom(index + 1),
      )
      if (supplied.supplies) return { index, value: supplied.value }
    }
    return { index: -1, value: undefined }
  }
  return resolveFrom(0)
}

const BROWSER_SUMMARY_FIELDS = ['headless', 'device_profile', 'touch_mode', 'orientation'] as const

/**
 * The four browser fields a stored runtime row (or a stack of rows, highest first)
 * applies, in either wire shape: the compact `browser` block, a v1 `browser_config`
 * section, or the browser.* paths a partial row lists in browser_config.
 */
export function runtimeBrowserSettings(...rows: Array<ScenarioRuntimeSettingsDraft | PartialRuntimeSettingsOverride | undefined | null>): RuntimeBrowserSettings | undefined {
  const browser: Record<string, unknown> = {}
  for (const field of BROWSER_SUMMARY_FIELDS) {
    const { index, value } = resolveRuntimeRowsValue(`browser.${field}`, rows)
    if (index >= 0 && value !== undefined && value !== null && value !== '') browser[field] = value
  }
  return Object.keys(browser).length > 0 ? browser as RuntimeBrowserSettings : undefined
}

/**
 * effectiveRuntimeSection resolves one section for display through override layers
 * ordered highest first (group, then scenario/run), laid over `base` (the script
 * section, when known): each layer contributes only the paths it lists, and a layer
 * that lists the whole section replaces it (v1 rows, and partial rows listing it).
 */
export function effectiveRuntimeSection<T>(
  section: string,
  layers: ReadonlyArray<RuntimeLayerInput | undefined>,
  base?: T,
): T | undefined {
  let value: T | undefined = cloneRuntimeValue(base)
  for (const layer of [...layers].reverse()) {
    if (!layer) continue
    value = overlayRuntimeOverrideSection<T>(value, layer, section)
  }
  return value
}

/**
 * Where a section's displayed value comes from: 'group' (the top layer) when it
 * lists the whole section, 'mixed' when it lists only some paths inside it,
 * otherwise the index of the first lower layer that lists anything in it, or
 * 'inherited' when none does.
 */
export function runtimeSectionSource(
  section: string,
  layers: ReadonlyArray<RuntimeLayerInput | undefined>,
): { layer: number; whole: boolean } | undefined {
  for (let index = 0; index < layers.length; index++) {
    const layer = layers[index]
    if (!layer) continue
    const state = runtimeLayerState(layer)
    if (!stateOverridesPath(state, section)) continue
    return { layer: index, whole: fieldsCoverPath(state.fields, normalizeRuntimeOverrideFieldPath(section) ?? section) }
  }
  return undefined
}

/** Whether a draft's runtime settings carry the group's iteration count (so the
 * compact group iterations field must not be sent beside them). */
export function runtimeDraftOwnsIterations(draft?: ScenarioRuntimeSettingsDraft): boolean {
  if (!draft) return false
  if (isPartialRuntimeDraft(draft)) return fieldsCoverPath(partialRuntimeState(draft).fields, 'run_logic.iterations')
  return draft.run_logic !== undefined || draft.iterations !== undefined
}
