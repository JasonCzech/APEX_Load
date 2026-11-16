import type { ParameterPatch } from '../types/inputs'

// The override check lives apart from inputsModel so run payload building
// (newTestRunModel, on the Test execution route) loads neither the inputs
// panel's layering and description helpers nor the parameter catalog.

/**
 * Parameter fields no override layer may change: the catalog's fields marked
 * overridable: false. parameterPatch.test.ts fails when this differs from the
 * catalog.
 */
export const NON_OVERRIDABLE_FIELDS: ReadonlySet<string> = new Set(['name', 'random_algorithm', 'scope', 'scope_id', 'type'])

/** Whether a parameter patch overrides at least one overridable field. */
export function hasParameterPatch(patch?: ParameterPatch): boolean {
  if (!patch) return false
  for (const [key, value] of Object.entries(patch)) {
    if (!NON_OVERRIDABLE_FIELDS.has(key) && value !== undefined && value !== null) return true
  }
  return false
}
