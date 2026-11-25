import { CANONICAL_RUNTIME_GROUPS, getCanonicalGroupForPath, getCanonicalRuntimeGroup, type CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'
import {
  LOG_LEVEL_OPTIONS,
  LOG_MAX_RESPONSE_BYTES,
  MAX_ERROR_RETRIES,
  MAX_PROTOCOL_TIMEOUT_MS,
  MAX_THINK_TIME_PERCENT,
  PACING_TYPE_OPTIONS,
  RETRY_BACKOFF_OPTIONS,
  THINK_TIME_TYPE_OPTIONS,
  type OverrideOption,
} from './runtime-settings/scenarioOverrideOptions'
import { CONCURRENCY_DEBUG_PROTOCOLS } from './debugConcurrencyModel'
import { HTTP_SOAP_OVERRIDE_FIELD_SPECS } from './runtime-settings/httpSoapOverrideFieldSpecs'
import { effectiveRuntimeValue, isBaseURLApplicable, overrideFieldValue } from './runtimeSettingsModel'
import { isSessionOverridden, promoteSessionOverrides, scriptDefaultHeaderValue, sessionOverridePaths, type DebugSessionOverrideDraft } from './debugSessionOverrides'
import type { ScriptConfig } from '../types/scripts'
import { isDebugHttpLikeProtocol } from './debuggerExperience'
import { effectiveRuntimeFieldLabel } from './runtime-settings/effectiveRuntimeSummaryModel'
import { formatOverrideEntryValue } from './runtime-settings/scenarioOverrideValues'
import { runtimeConfigField, runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'
import { MAX_THINK_TIME_MULTIPLIER, thinkTimeUsesStdDeviation } from './thinkTimeConfig'

// The fields the debugger's session runtime overrides editor offers, by
// canonical group. Kept apart from debugSessionOverrides.ts so this table and
// its option lists load with the lazy editor, not with the ScriptEditor chunk.

/** 'presence' is an on/off for a block whose presence is the setting (the SOAP
 * timestamp): on writes the block, off lists the path with no value. */
export type DebugOverrideFieldKind = 'text' | 'url' | 'number' | 'select' | 'tri' | 'secret' | 'username' | 'presence'

export interface DebugOverrideFieldSpec {
  path: string
  label: string
  kind: DebugOverrideFieldKind
  group: CanonicalRuntimeGroupId
  /**
   * 'http' = HTTP-like protocols only; 'soap' = SOAP only; 'target' = every
   * protocol whose executor reads config.base_url; 'multiVUser' = concurrency-capable
   * protocols when multi-VUser pacing overrides are active; unset = every protocol.
   */
  scope?: 'http' | 'soap' | 'target' | 'multiVUser'
  /**
   * Shown only while the effective think-time type uses it (std dev for
   * gaussian, percentages for random_percentage), or while the session sets it.
   */
  thinkTimeMode?: 'std' | 'percent'
  /** Shown only while the effective pacing type uses it, or while the session sets it. */
  pacingModes?: readonly string[]
  /**
   * A WS-Security UsernameToken leaf that only makes sense on a token: with no
   * username in the script or the session, an override would allocate a token
   * that validation then refuses (username and password are required).
   */
  requiresUsernameToken?: boolean
  options?: readonly OverrideOption[]
  min?: number
  max?: number
  /** Accepts decimals (think-time multiplier). */
  decimal?: boolean
  /**
   * A select choice that overrides the path with the empty value, apart from
   * Inherit: the script's pinned HTTP version or auth scheme turned off for the
   * session (auto-negotiate, no authentication).
   */
  explicitEmptyLabel?: string
}

type AuthoredDebugOverrideField = Omit<DebugOverrideFieldSpec, 'label' | 'group'> & Partial<Pick<DebugOverrideFieldSpec, 'label' | 'group'>>

const DEBUG_RENDERED_KINDS: ReadonlySet<string> = new Set<DebugOverrideFieldKind>(['text', 'url', 'number', 'select', 'tri', 'secret', 'username'])

/**
 * The HTTP and SOAP session fields: every shared spec the debugger offers
 * (httpSoapOverrideFieldSpecs, `debug`), with its control kind, options and
 * bounds, so the scenario editor and the debugger state each field once.
 */
const HTTP_SOAP_DEBUG_OVERRIDE_FIELDS: readonly AuthoredDebugOverrideField[] = HTTP_SOAP_OVERRIDE_FIELD_SPECS
  .filter(spec => spec.debug)
  .flatMap(spec => {
    if (!DEBUG_RENDERED_KINDS.has(spec.kind)) throw new Error(`debug override field ${spec.path}: the debugger has no ${spec.kind} control`)
    const field: AuthoredDebugOverrideField = {
      path: spec.path,
      kind: spec.kind as DebugOverrideFieldKind,
      scope: spec.path.startsWith('soap.') ? 'soap' : 'http',
      ...(spec.options ? { options: spec.options } : {}),
      ...(spec.min !== undefined ? { min: spec.min } : {}),
      ...(spec.max !== undefined ? { max: spec.max } : {}),
      ...(spec.explicitEmptyLabel ? { explicitEmptyLabel: spec.explicitEmptyLabel } : {}),
      ...(spec.requiresUsernameToken ? { requiresUsernameToken: true } : {}),
    }
    // The timestamp block's presence (no catalog path) is switched on or off
    // just before its lifetime.
    return spec.path === 'soap.ws_security.timestamp.ttl_seconds'
      ? [{ path: 'soap.ws_security.timestamp', label: 'WS-Security timestamp', kind: 'presence', group: 'security_proxy_auth', scope: 'soap' }, field]
      : [field]
  })

// Think-time and retry upper bounds are the ones script validation enforces at
// run start (scenarioOverrideOptions.parity.test.ts ties the constants to the
// Go limits). A row without a catalog path (the SOAP timestamp presence switch)
// names its own label and group.
const AUTHORED_DEBUG_OVERRIDE_FIELDS: readonly AuthoredDebugOverrideField[] = [
  { path: 'base_url', kind: 'url', scope: 'target' },
  { path: 'think_time.type', kind: 'select', options: THINK_TIME_TYPE_OPTIONS },
  { path: 'think_time.mean_ms', kind: 'number', min: 0, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'think_time.std_ms', kind: 'number', min: 0, max: MAX_PROTOCOL_TIMEOUT_MS, thinkTimeMode: 'std' },
  { path: 'think_time.min_percent', kind: 'number', min: 0, max: MAX_THINK_TIME_PERCENT, decimal: true, thinkTimeMode: 'percent' },
  { path: 'think_time.max_percent', kind: 'number', min: 0, max: MAX_THINK_TIME_PERCENT, decimal: true, thinkTimeMode: 'percent' },
  { path: 'think_time.min_ms', kind: 'number', min: 0, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'think_time.max_ms', kind: 'number', min: 0, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'think_time.multiplier', kind: 'number', min: 0, max: MAX_THINK_TIME_MULTIPLIER, decimal: true },
  { path: 'think_time.limit_ms', kind: 'number', min: 0, max: MAX_PROTOCOL_TIMEOUT_MS },
  ...HTTP_SOAP_DEBUG_OVERRIDE_FIELDS,
  { path: 'error_handling.max_retries', kind: 'number', min: 0, max: MAX_ERROR_RETRIES },
  { path: 'error_handling.retry_delay_ms', kind: 'number', min: 1, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'error_handling.retry_backoff', kind: 'select', options: RETRY_BACKOFF_OPTIONS },
  { path: 'error_handling.snapshot_on_error', kind: 'tri' },
  // The script's VUser log level (disabled/standard/extended), apart from the
  // debugger's own Log level option, which filters only the debugger log.
  { path: 'log.level', kind: 'select', options: LOG_LEVEL_OPTIONS },
  { path: 'log.on_error_only', kind: 'tri' },
  { path: 'log.max_response_bytes', kind: 'number', min: 0, max: LOG_MAX_RESPONSE_BYTES },
]

const AUTHORED_MULTI_VUSER_DEBUG_OVERRIDE_FIELDS: readonly AuthoredDebugOverrideField[] = [
  // Inter-iteration pacing (honored in multi-VUser debug runs; skipped in single-VUser replay).
  { path: 'pacing.type', kind: 'select', scope: 'multiVUser', options: PACING_TYPE_OPTIONS },
  { path: 'pacing.delay_ms', kind: 'number', scope: 'multiVUser', pacingModes: ['fixed_delay'], min: 0, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'pacing.min_delay_ms', kind: 'number', scope: 'multiVUser', pacingModes: ['random_delay'], min: 0, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'pacing.max_delay_ms', kind: 'number', scope: 'multiVUser', pacingModes: ['random_delay'], min: 0, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'pacing.interval_ms', kind: 'number', scope: 'multiVUser', pacingModes: ['fixed_interval'], min: 0, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'pacing.min_interval_ms', kind: 'number', scope: 'multiVUser', pacingModes: ['random_interval'], min: 0, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'pacing.max_interval_ms', kind: 'number', scope: 'multiVUser', pacingModes: ['random_interval'], min: 0, max: MAX_PROTOCOL_TIMEOUT_MS },
  { path: 'pacing.tps', kind: 'number', scope: 'multiVUser', pacingModes: ['tps'], min: 0, max: 1_000_000, decimal: true },
]

function materializeDebugOverrideField(spec: AuthoredDebugOverrideField): DebugOverrideFieldSpec {
  const field = runtimeConfigField(spec.path)
  if (!field) {
    if (spec.label && spec.group) return { ...spec, label: spec.label, group: spec.group }
    throw new Error(`debug override field ${spec.path} is not a config catalog path`)
  }
  return { ...spec, label: runtimeConfigFieldDisplayLabel(spec.path)!, group: field.group }
}

// Each field takes its label (unit included) and canonical group from the
// generated config catalog, so the debugger, the group editor and the run
// report call one field the same thing and file it in the same group.
export const DEBUG_OVERRIDE_FIELDS: readonly DebugOverrideFieldSpec[] = AUTHORED_DEBUG_OVERRIDE_FIELDS.map(materializeDebugOverrideField)

/** Additional debug session override fields available only in multi-VUser runs. */
export const MULTI_VUSER_DEBUG_OVERRIDE_FIELDS: readonly DebugOverrideFieldSpec[] = AUTHORED_MULTI_VUSER_DEBUG_OVERRIDE_FIELDS.map(materializeDebugOverrideField)

const ALL_DEBUG_OVERRIDE_FIELDS: readonly DebugOverrideFieldSpec[] = [...DEBUG_OVERRIDE_FIELDS, ...MULTI_VUSER_DEBUG_OVERRIDE_FIELDS]

/** The header map whose keys the editor overrides one at a time (http.default_headers.NAME). */
export const DEBUG_HEADER_MAP_PATH = 'http.default_headers'

/** The heading of the per-header editor the panel renders for HTTP-like protocols. */
export const DEBUG_HEADER_EDITOR_LABEL = 'Default headers'

export { isDebugHttpLikeProtocol }

/** Whether a field's protocol scope admits `protocol`. */
function fieldAppliesToProtocol(field: DebugOverrideFieldSpec, protocol?: string, multiVUser = false): boolean {
  if (field.scope === undefined) return true
  if (field.scope === 'multiVUser') {
    const normalized = (protocol || 'http').trim().toLowerCase() || 'http'
    return multiVUser && CONCURRENCY_DEBUG_PROTOCOLS.has(normalized)
  }
  if (field.scope === 'http') return isDebugHttpLikeProtocol(protocol)
  // The catalog's base_url protocols decide, by protocol family (jms-solace is
  // JMS, http/2 is HTTP): messaging, database, network, device and Java VUser
  // executors never read config.base_url.
  if (field.scope === 'target') return isBaseURLApplicable(protocol)
  return (protocol || '').trim().toLowerCase() === 'soap'
}

/** Whether the effective think-time type uses a mode-specific field. */
export function thinkTimeModeUsesField(spec: DebugOverrideFieldSpec, thinkTimeType: unknown): boolean {
  if (spec.thinkTimeMode === undefined) return true
  const type = typeof thinkTimeType === 'string' ? thinkTimeType.trim().toLowerCase() : ''
  return spec.thinkTimeMode === 'std' ? thinkTimeUsesStdDeviation(type) : type === 'random_percentage'
}

/** Whether the effective pacing type uses a mode-specific field. */
export function pacingModeUsesField(spec: DebugOverrideFieldSpec, pacingType: unknown): boolean {
  if (!spec.pacingModes) return true
  const type = typeof pacingType === 'string' ? pacingType.trim().toLowerCase() : ''
  return spec.pacingModes.includes(type)
}

/** Session overrides cover these settings only; the rest come from the script's runtime settings. */
export const DEBUG_SESSION_OVERRIDE_SCOPE = 'Session overrides cover the base URL, HTTP, SOAP, think time, error handling and logging settings.'

/**
 * What the panel renders as rail search references, so debug search hits exactly what it shows:
 * the offered fields (mode-specific think-time/pacing fields only while the effective type uses
 * them or the session sets them, as the panel filters them), and for HTTP-like protocols the
 * Default headers editor with each session header row.
 */
export function debugOverrideSearchFields(
  protocol?: string,
  shown: { thinkTimeType?: unknown; pacingType?: unknown; multiVUser?: boolean; overrides?: DebugSessionOverrideDraft } = {},
): Array<{ path: string; group: CanonicalRuntimeGroupId; label: string }> {
  const multiVUser = Boolean(shown.multiVUser)
  const fields = ALL_DEBUG_OVERRIDE_FIELDS
    .filter(field => fieldAppliesToProtocol(field, protocol, multiVUser))
    .filter(field => (
      (thinkTimeModeUsesField(field, shown.thinkTimeType) && pacingModeUsesField(field, shown.pacingType))
      || isSessionOverridden(shown.overrides, field.path, multiVUser)
    ))
    .map(field => ({ path: field.path, group: field.group, label: field.label }))
  if (!isDebugHttpLikeProtocol(protocol)) return fields
  const headerGroup: CanonicalRuntimeGroupId = 'protocol_behavior_session'
  return [
    ...fields,
    { path: DEBUG_HEADER_MAP_PATH, group: headerGroup, label: DEBUG_HEADER_EDITOR_LABEL },
    ...sessionHeaderOverrides(shown.overrides).map(row => ({ path: row.path, group: headerGroup, label: `Header ${row.name}` })),
  ]
}

/** The fields a group offers for a protocol. */
export function debugOverrideFieldsFor(group: CanonicalRuntimeGroupId, protocol?: string, multiVUser = false): DebugOverrideFieldSpec[] {
  return ALL_DEBUG_OVERRIDE_FIELDS.filter(field => field.group === group && fieldAppliesToProtocol(field, protocol, multiVUser))
}

/** The session's per-header overrides (name → value; undefined = explicit removal). */
export function sessionHeaderOverrides(draft?: DebugSessionOverrideDraft): Array<{ name: string; path: string; value: unknown }> {
  const prefix = `${DEBUG_HEADER_MAP_PATH}.`
  return sessionOverridePaths(draft)
    .filter(path => path.startsWith(prefix))
    .map(path => ({ name: path.slice(prefix.length), path, value: overrideFieldValue(draft, path) }))
}

/** Every overridden path no field control renders (so each still has a reset). */
export function unrenderedSessionOverrides(draft: DebugSessionOverrideDraft | undefined, protocol?: string, multiVUser = false): string[] {
  const httpLike = isDebugHttpLikeProtocol(protocol)
  const rendered = new Set(ALL_DEBUG_OVERRIDE_FIELDS.filter(field => fieldAppliesToProtocol(field, protocol, multiVUser)).map(field => field.path))
  return sessionOverridePaths(draft, multiVUser).filter(path => !rendered.has(path) && !(httpLike && path.startsWith(`${DEBUG_HEADER_MAP_PATH}.`)))
}

export interface PromotePreviewRow {
  path: string
  label: string
  /** The script's own value now, formatted (credentials hidden), or "Not set". */
  current: string
  /** The value promotion writes, formatted the same way. */
  next: string
}

export interface PromotePreviewGroup {
  groupId: CanonicalRuntimeGroupId | 'other'
  label: string
  rows: PromotePreviewRow[]
}

function scriptValueAt(config: ScriptConfig, path: string): unknown {
  const prefix = `${DEBUG_HEADER_MAP_PATH}.`
  if (path.startsWith(prefix)) return scriptDefaultHeaderValue(config, path.slice(prefix.length))
  const resolved = effectiveRuntimeValue(path, { script: config })
  return resolved.provenance === 'script' ? resolved.value : undefined
}

/**
 * What Promote would write, by canonical group in rail order: each promotable
 * path with the script's current value and the session's value, plus the
 * paths promotion leaves in the session (no script setting holds them).
 */
export function sessionPromotePreview(config: ScriptConfig, draft?: DebugSessionOverrideDraft, multiVUser = false): { groups: PromotePreviewGroup[]; skipped: string[]; count: number } {
  const { promoted, skipped } = promoteSessionOverrides(config, draft, multiVUser)
  const byGroup = new Map<CanonicalRuntimeGroupId | 'other', PromotePreviewRow[]>()
  for (const path of promoted) {
    const spec = ALL_DEBUG_OVERRIDE_FIELDS.find(field => field.path === path)
    const groupId = spec?.group ?? getCanonicalGroupForPath(path) ?? 'other'
    const current = scriptValueAt(config, path)
    const row: PromotePreviewRow = {
      path,
      label: spec?.label ?? effectiveRuntimeFieldLabel(path),
      current: current === undefined ? 'Not set' : formatOverrideEntryValue(path, current),
      next: formatOverrideEntryValue(path, overrideFieldValue(draft, path)),
    }
    byGroup.set(groupId, [...(byGroup.get(groupId) ?? []), row])
  }
  const order = (id: CanonicalRuntimeGroupId | 'other') => (id === 'other' ? Number.MAX_SAFE_INTEGER : CANONICAL_RUNTIME_GROUPS.findIndex(group => group.id === id))
  const groups = [...byGroup.entries()]
    .sort(([left], [right]) => order(left) - order(right))
    .map(([groupId, rows]) => ({ groupId, label: groupId === 'other' ? 'Other settings' : getCanonicalRuntimeGroup(groupId).label, rows }))
  return { groups, skipped, count: promoted.length }
}

