import type { ReactNode } from 'react'

import type { ScenarioRuntimeSettingsDraft } from '../../types'

/**
 * Renders one override control with its provenance badge and reset action.
 * `alsoPaths` are further override paths the control writes: the field reads
 * as overridden when any of them is listed.
 */
export type RuntimeOverrideFieldRenderer = (
  path: string,
  label: string,
  control: ReactNode,
  wide?: boolean,
  onReset?: () => void,
  alsoPaths?: string[],
) => ReactNode

/**
 * What a scenario editor tab reads and writes on the focused layer (a group's
 * override row, or the scenario default row). Every edit goes through the
 * runtime settings model, which lists exactly the paths a control changes.
 */
export interface RuntimeOverrideTabContext {
  /** This layer's stored row, undefined while it overrides nothing. */
  row: ScenarioRuntimeSettingsDraft | undefined
  /** This layer's row (empty while it overrides nothing). */
  draft: ScenarioRuntimeSettingsDraft
  /** Stores the next row (an empty row becomes no override). */
  commit: (next: ScenarioRuntimeSettingsDraft) => void
  /** Lists the changed leaves of a section edit on this layer (an undefined leaf inherits). */
  editSection: (section: string, next: object) => void
  resetPaths: (...paths: string[]) => void
  /** Whether this layer overrides a path, and the value it holds there. */
  overridden: (path: string) => boolean
  overrideValue: (path: string) => unknown
  /** This layer's boolean override, or undefined while it sets no value. */
  boolOverride: (path: string) => boolean | undefined
  /** This layer's string override ("" for a covered path with no value), or undefined while it inherits. */
  stringOverride: (path: string) => string | undefined
  /** What a tri-state's Inherit resolves to, given the lower layers' and the effective value. */
  triInherited: (paths: string | string[], inheritedValue: boolean, sectionValue: boolean) => boolean
  field: RuntimeOverrideFieldRenderer
}

/** The HTTP cache toggle writes both switches once browser emulation sets simulate_cache. */
export const HTTP_CACHE_PATHS = ['http.cache_enabled', 'browser_emulation.cache.simulate_cache'] as const

export function hasRuntimeOverrideValue(value: unknown): boolean {
  return value !== undefined && value !== null && value !== '' && !(Array.isArray(value) && value.length === 0)
}
