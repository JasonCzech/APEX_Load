import type { PartialRuntimeSettingsOverride, RuntimeSettingsOverride, ScenarioRuntimeSettingsDraft } from '../types/runtimeSettings'
import {
  prepareRuntimeOverrideReader,
  resetOverrideField,
  RUNTIME_PROTOCOL_OVERRIDE_SECTIONS,
  sameRuntimeValue,
  setOverrideField,
  upgradeRuntimeDraftToPartial,
} from './runtimeSettingsModel'

/** Field keys the Command Center dialog may send, mirroring the backend set. */
export const EDITABLE_RUNTIME_FIELD_KEYS = [
  'results',
  'iterations',
  'pacing',
  'think_time',
  'error_handling',
  'browser',
  'log_level',
  'auto_transactions',
  'base_url',
  'log',
  'run_logic',
  'http',
  'websocket',
  'web_runtime',
  'browser_config',
  'browser_emulation',
  'java_vuser',
] as const

// Compile-time coverage guard: every RuntimeSettingsOverride field except the
// deliberately non-editable env/redaction_rules must appear in the editable
// field list. Adding an override section without widening the dialog's model
// fails tsc instead of silently omitting the field from change detection.
type NonEditableOverrideKey = 'env' | 'redaction_rules'
type CoverageGap = Exclude<
  keyof RuntimeSettingsOverride,
  NonEditableOverrideKey | (typeof EDITABLE_RUNTIME_FIELD_KEYS)[number]
>
const editableFieldCoverageCheck: CoverageGap extends never ? true : CoverageGap = true
void editableFieldCoverageCheck

/**
 * Every field key the Command Center PATCH accepts (pkg/api
 * commandCenterRuntimeFieldKeys): the shared replace-style set plus the SOAP
 * and native protocol sections. The dialog uses the server's editable_fields
 * when the view carries them; this list is the fallback and the parity anchor
 * (groupRuntimeSettingsModel.parity.test.ts reads the Go key set).
 */
export const COMMAND_CENTER_PATCH_FIELD_KEYS = [
  ...EDITABLE_RUNTIME_FIELD_KEYS,
  'soap',
  ...RUNTIME_PROTOCOL_OVERRIDE_SECTIONS,
] as const

// Second guard over the full stored-row type: a section added to
// PartialRuntimeSettingsOverride (SOAP, a native protocol section) without
// joining the PATCH key list fails tsc.
type PatchCoverageGap = Exclude<
  keyof PartialRuntimeSettingsOverride,
  NonEditableOverrideKey | 'override_fields' | (typeof COMMAND_CENTER_PATCH_FIELD_KEYS)[number]
>
const patchFieldCoverageCheck: PatchCoverageGap extends never ? true : PatchCoverageGap = true
void patchFieldCoverageCheck

/** Effective value of one override field, resolving legacy aliases the way
 * execution does: when the canonical section is present it wins outright, even
 * if its value for the aliased field is unset. */
export function effectiveRuntimeFieldValue(settings: RuntimeSettingsOverride | undefined, key: string): unknown {
  if (!settings) return undefined
  switch (key) {
    case 'iterations':
      return settings.run_logic !== undefined ? settings.run_logic.iterations : settings.iterations
    case 'log_level':
      return settings.log !== undefined ? (settings.log.level || undefined) : (settings.log_level || undefined)
    case 'auto_transactions':
      return settings.run_logic !== undefined
        ? (settings.run_logic.auto_transactions || undefined)
        : (settings.auto_transactions || undefined)
    case 'browser':
      return settings.browser_config ?? settings.browser
    case 'base_url':
      return settings.base_url || undefined
    default:
      return (settings as unknown as Record<string, unknown>)[key]
  }
}

/** Field keys whose effective value differs between two override payloads. */
export function changedRuntimeFieldKeys(
  before: RuntimeSettingsOverride | undefined,
  after: RuntimeSettingsOverride | undefined,
): string[] {
  return EDITABLE_RUNTIME_FIELD_KEYS.filter(key => {
    const fromValue = effectiveRuntimeFieldValue(before, key)
    const toValue = effectiveRuntimeFieldValue(after, key)
    return JSON.stringify(fromValue ?? null) !== JSON.stringify(toValue ?? null)
  })
}

/**
 * The user's edits (`edited` against the row it was opened on, `baseline`)
 * written onto a newer row (`latest`), path by path: a path the user set or
 * changed takes the user's value, a path the user reset is reset, and every
 * path the user did not touch keeps the newer row's value. Returns the paths
 * it wrote, so the dialog can say which edits it carried over.
 */
export function reapplyRuntimeEdits(
  baseline: ScenarioRuntimeSettingsDraft | undefined,
  edited: ScenarioRuntimeSettingsDraft | undefined,
  latest: ScenarioRuntimeSettingsDraft | undefined,
): { draft: ScenarioRuntimeSettingsDraft | undefined; paths: string[] } {
  const before = prepareRuntimeOverrideReader(upgradeRuntimeDraftToPartial(baseline))
  const after = prepareRuntimeOverrideReader(upgradeRuntimeDraftToPartial(edited))
  const removed = before.fields.filter(path => !after.fields.includes(path))
  const written = after.fields.filter(path => !before.fields.includes(path) || !sameRuntimeValue(before.value(path), after.value(path)))
  if (removed.length === 0 && written.length === 0) return { draft: latest, paths: [] }
  let draft = latest
  for (const path of removed) draft = resetOverrideField(draft, path)
  for (const path of written) draft = setOverrideField(draft, path, after.value(path))
  return { draft, paths: [...new Set([...removed, ...written])].sort() }
}
