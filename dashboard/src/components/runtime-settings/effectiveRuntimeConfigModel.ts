import type { ScriptConfig, ScriptDefinition } from '../../types/scripts'
import {
  RUNTIME_CONFIG_FIELDS,
  runtimeConfigFieldDisplayLabel,
  type RuntimeConfigFieldMeta,
} from '../../types/generated/runtimeConfigCatalog'
import { isSensitiveCredentialPreviewKey, isSensitiveCredentialPreviewName } from '../credentialPreviewPolicy'
import { isPasswordLikeFieldName } from '../inspectorHeadersModel'
import { debugContinuesAfterFailure } from '../scriptSidebarModel'
import type { ReplayOptionsState } from '../scriptEditorState'
import {
  effectiveDebugValue,
  inheritedDebugValue,
  isSessionOverridden,
  type DebugSessionOverrideDraft,
} from '../debugSessionOverrides'
import {
  catalogFieldsForProtocol,
  getCanonicalRuntimeGroup,
  getCanonicalRuntimeGroupsForProtocol,
  type CanonicalRuntimeGroupId,
} from './canonicalRuntimeTaxonomy'

export type EffectiveConfigSource =
  | 'session-override'
  | 'debug-option'
  | 'script-explicit'
  | 'catalog-default'

export interface EffectiveRuntimeFieldEntry {
  path: string
  overridePath: string
  groupId: CanonicalRuntimeGroupId
  label: string
  baselineValue: unknown
  effectiveValue: unknown
  defaultValue: unknown
  source: EffectiveConfigSource
  isOverridden: boolean
  sensitive: boolean
}

export interface EffectiveRuntimeGroupSummary {
  groupId: CanonicalRuntimeGroupId
  label: string
  fields: EffectiveRuntimeFieldEntry[]
  overriddenCount: number
  modifiedCount: number
}

export interface EffectiveRuntimeConfigModel {
  protocol: string
  groups: EffectiveRuntimeGroupSummary[]
  totalOverriddenCount: number
  overriddenFields: EffectiveRuntimeFieldEntry[]
}

export const SECRET_MASK = '••••••'

/**
 * A field whose whole value is a credential: secret, always sealed, an import
 * reference, or credential-named. A conditionally sealed field (a URL, a
 * header or property map) is not: the debugger shows its script value with
 * only the credential-shaped parts hidden (withoutCredentialParts).
 */
export function isWholeValueSensitiveCatalogField(field: RuntimeConfigFieldMeta): boolean {
  return Boolean(
    field.secret
    || field.sealed === 'always'
    || field.import_reference
    || isSensitiveCredentialPreviewName(field.path)
    || isSensitiveCredentialPreviewName(field.label)
    || isPasswordLikeFieldName(field.path)
    || isPasswordLikeFieldName(field.label),
  )
}

/** Any sealed field, conditionally sealed ones included (authoring surfaces that mask them whole). */
export function isSensitiveCatalogField(field: RuntimeConfigFieldMeta): boolean {
  return Boolean(field.sealed) || isWholeValueSensitiveCatalogField(field)
}

// scheme://user:password@host: the userinfo before an authority's '@'.
const URL_USERINFO_PATTERN = /([a-z][a-z0-9+.-]*:\/\/)[^\s/?#@]+@/gi

/**
 * A conditionally sealed value with its credential-shaped parts hidden: URL
 * userinfo, and the values of credential-named keys (an Authorization
 * header, a password property). Everything else shows as written.
 */
export function withoutCredentialParts(value: unknown): unknown {
  if (typeof value === 'string') return value.replace(URL_USERINFO_PATTERN, `$1${SECRET_MASK}@`)
  if (Array.isArray(value)) return value.map(withoutCredentialParts)
  if (value && typeof value === 'object') {
    return Object.fromEntries(Object.entries(value as Record<string, unknown>).map(([key, child]) => [
      key,
      isSensitiveCredentialPreviewKey(key) ? maskIfSensitive(child, true) : withoutCredentialParts(child),
    ]))
  }
  return value
}

/** A catalog field's value as the debugger may show it. */
export function catalogFieldDisplayValue(field: RuntimeConfigFieldMeta, value: unknown): unknown {
  if (isWholeValueSensitiveCatalogField(field)) return maskIfSensitive(value, true)
  return field.sealed === 'conditional' ? withoutCredentialParts(value) : value
}

function maskIfSensitive(value: unknown, sensitive: boolean): unknown {
  if (!sensitive) return value
  if (value === undefined || value === null || value === '') return value
  return SECRET_MASK
}

function resolveDebugOptionOverride(
  overridePath: string,
  debugOptions: Pick<ReplayOptionsState, 'ignoreThinkTime' | 'afterFailure' | 'logLevel' | 'runtimeOverrides'>,
  script: ScriptDefinition,
  baselineValue: unknown,
): { matched: boolean; value: unknown } {
  if (overridePath === 'think_time.ignore' && debugOptions.ignoreThinkTime) {
    if (baselineValue === true) return { matched: false, value: undefined }
    return { matched: true, value: true }
  }
  if (overridePath === 'error_handling.continue_on_error' && debugOptions.afterFailure !== 'test-run') {
    const value = debugContinuesAfterFailure(debugOptions, script)
    if (Boolean(baselineValue) === value) return { matched: false, value: undefined }
    return { matched: true, value }
  }
  return { matched: false, value: undefined }
}

/**
 * Pure catalog-backed selector resolving effective Debug runtime values from
 * session overrides, Debug replay options, explicit script defaults, and engine defaults.
 */
export function buildEffectiveRuntimeConfigModel({
  script,
  debugOptions,
  engineDefaults,
}: {
  script: ScriptDefinition
  debugOptions: Pick<ReplayOptionsState, 'ignoreThinkTime' | 'afterFailure' | 'logLevel' | 'runtimeOverrides'>
  engineDefaults?: ScriptConfig
}): EffectiveRuntimeConfigModel {
  const overrides: DebugSessionOverrideDraft | undefined = debugOptions.runtimeOverrides
  const layers = { session: overrides, script: script.config, engine: engineDefaults }
  const fieldsByGroup = new Map<CanonicalRuntimeGroupId, EffectiveRuntimeFieldEntry[]>()

  for (const group of getCanonicalRuntimeGroupsForProtocol(script.protocol, 'author')) {
    fieldsByGroup.set(group.id, [])
  }

  const allowedPaths = new Set(catalogFieldsForProtocol(script.protocol, 'author').map(item => item.path))
  for (const field of RUNTIME_CONFIG_FIELDS) {
    if (!allowedPaths.has(field.path)) continue
    const overridePath = field.path.replace(/^config\./, '')
    const groupId = field.group
    const sensitive = isWholeValueSensitiveCatalogField(field)

    const baselineResolved = inheritedDebugValue(overridePath, {
      script: script.config,
      engine: engineDefaults,
    })
    const baselineOrDefault = baselineResolved.value ?? field.default
    const debugOptionOverride = resolveDebugOptionOverride(overridePath, debugOptions, script, baselineOrDefault)
    const effectiveResolved = effectiveDebugValue(overridePath, layers)

    let source: EffectiveConfigSource
    let rawEffectiveValue = effectiveResolved.value

    if (debugOptionOverride.matched) {
      source = 'debug-option'
      rawEffectiveValue = debugOptionOverride.value
    } else if (isSessionOverridden(overrides, overridePath) && effectiveResolved.provenance === 'session_override') {
      source = 'session-override'
    } else if (baselineResolved.provenance === 'script') {
      source = 'script-explicit'
    } else {
      source = 'catalog-default'
    }

    const entry: EffectiveRuntimeFieldEntry = {
      path: field.path,
      overridePath,
      groupId,
      label: runtimeConfigFieldDisplayLabel(field.path) || field.label,
      baselineValue: catalogFieldDisplayValue(field, baselineResolved.value),
      effectiveValue: catalogFieldDisplayValue(field, rawEffectiveValue),
      defaultValue: catalogFieldDisplayValue(field, field.default),
      source,
      isOverridden: source === 'session-override' || source === 'debug-option',
      sensitive,
    }

    const bucket = fieldsByGroup.get(groupId)
    if (bucket) {
      bucket.push(entry)
    } else {
      fieldsByGroup.set(groupId, [entry])
    }
  }

  const groups: EffectiveRuntimeGroupSummary[] = []
  for (const [groupId, fields] of fieldsByGroup.entries()) {
    const group = getCanonicalRuntimeGroup(groupId)
    groups.push({
      groupId,
      label: group.label,
      fields,
      overriddenCount: fields.filter(item => item.isOverridden).length,
      modifiedCount: fields.filter(item => item.isOverridden || item.source === 'script-explicit').length,
    })
  }

  const overriddenFields = groups.flatMap(group => group.fields.filter(field => field.isOverridden))
  return {
    protocol: script.protocol,
    groups,
    totalOverriddenCount: overriddenFields.length,
    overriddenFields,
  }
}

/** Formats a resolved runtime value for display without leaking sealed credentials. */
export function formatEffectiveRuntimeValue(value: unknown, sensitive = false): string {
  if (sensitive && value !== undefined && value !== null && value !== '') return SECRET_MASK
  if (value === undefined || value === null || value === '') return 'Default / unset'
  if (typeof value === 'boolean') return value ? 'Enabled' : 'Disabled'
  if (Array.isArray(value)) return value.length === 0 ? 'None' : value.join(', ')
  if (typeof value === 'object') return JSON.stringify(value)
  return String(value)
}
