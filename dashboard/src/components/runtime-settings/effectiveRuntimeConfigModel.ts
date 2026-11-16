import type { ScriptConfig, ScriptDefinition } from '../../types/scripts'
import {
  RUNTIME_CONFIG_FIELDS,
  runtimeConfigFieldDisplayLabel,
  type RuntimeConfigFieldMeta,
} from '../../types/generated/runtimeConfigCatalog'
import { isSensitiveCredentialPreviewName } from '../credentialPreviewPolicy'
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

export function isSensitiveCatalogField(field: RuntimeConfigFieldMeta): boolean {
  return Boolean(
    field.secret
    || field.sealed
    || field.import_reference
    || isSensitiveCredentialPreviewName(field.path)
    || isSensitiveCredentialPreviewName(field.label)
    || isPasswordLikeFieldName(field.path)
    || isPasswordLikeFieldName(field.label),
  )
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
    const sensitive = isSensitiveCatalogField(field)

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
      baselineValue: maskIfSensitive(baselineResolved.value, sensitive),
      effectiveValue: maskIfSensitive(rawEffectiveValue, sensitive),
      defaultValue: maskIfSensitive(field.default, sensitive),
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
