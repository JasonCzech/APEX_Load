import { overrideFieldValue } from './runtimeSettingsModel'
import { sessionOverridePaths, type DebugSessionOverrideDraft } from './debugSessionOverrides'
import { effectiveRuntimeFieldLabel } from './runtime-settings/effectiveRuntimeSummaryModel'
import { formatOverrideEntryValue } from './runtime-settings/scenarioOverrideValues'

// One Run configuration row per session override: the field's label (a header
// by its name) and the value the run applies, credentials hidden. Imported only
// by the lazy DebugSessionOverrideRunRows, so the label tables stay out of the
// ScriptEditor chunk.

export interface DebugSessionOverrideRunRow { path: string; label: string; value: string }

export function debugSessionOverrideRunRows(session?: DebugSessionOverrideDraft, multiVUser = false): DebugSessionOverrideRunRow[] {
  return sessionOverridePaths(session, multiVUser).map(path => {
    const value = overrideFieldValue(session, path)
    return {
      path,
      label: effectiveRuntimeFieldLabel(path),
      value: value === undefined ? 'Removed for this session' : formatOverrideEntryValue(path, value),
    }
  })
}
