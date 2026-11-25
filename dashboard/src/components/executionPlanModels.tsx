import type { ScenarioDataPoolBinding } from '../types'
import type { GroupParameterOverrides } from '../types/inputs'
import type { PartialRuntimeSettingsOverride } from '../types/runtimeSettings'
import { overrideCount } from './inputsModel'
import { isPartialRuntimeDraft, legacyRuntimeOverrideFields, runtimeOverrideFieldPaths } from './runtimeSettingsModel'

export const RUN_MODE_OPTIONS = [
  { value: 'parallel', label: 'In parallel' },
  { value: 'sequential', label: 'One after another' },
]

export function runModeLabel(mode: string): string {
  return RUN_MODE_OPTIONS.find(option => option.value === mode)?.label || mode
}

export const FAILURE_POLICY_OPTIONS = [
  { value: 'halt', label: 'Stop the plan', summary: 'stops the plan if it fails' },
  { value: 'skip', label: 'Continue with the next', summary: 'continues if it fails' },
]

export function hasPlanEntryRuntimeOverrides(overrides?: PartialRuntimeSettingsOverride | null): overrides is PartialRuntimeSettingsOverride {
  return overrides !== undefined && overrides !== null
}

export function planEntryOverridePaths(overrides?: PartialRuntimeSettingsOverride): string[] {
  if (!overrides) return []
  return isPartialRuntimeDraft(overrides) ? runtimeOverrideFieldPaths(overrides) : legacyRuntimeOverrideFields(overrides)
}

export function entryInputsBadge(entry: { data_pools: ScenarioDataPoolBinding[]; parameter_overrides?: GroupParameterOverrides }): string {
  const parts: string[] = []
  const bindingCount = entry.data_pools.length
  const overrideTotal = overrideCount(entry.parameter_overrides)
  if (bindingCount > 0) parts.push(`${bindingCount} data binding${bindingCount === 1 ? '' : 's'}`)
  if (overrideTotal > 0) parts.push(`${overrideTotal} parameter override${overrideTotal === 1 ? '' : 's'}`)
  return parts.join(' · ')
}
