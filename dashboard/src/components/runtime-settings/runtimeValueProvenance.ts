// The provenance vocabulary of the scenario, run and debug surfaces, kept in a
// leaf module so the runtime settings model and the taxonomy share one set of
// words without importing each other.

/** Where an effective runtime value comes from on the scenario and debug surfaces. */
export type RuntimeValueProvenance =
  | 'group_override'
  | 'scenario_default'
  | 'script'
  | 'engine_default'
  | 'session_override'

export const RUNTIME_VALUE_PROVENANCE_LABELS: Readonly<Record<RuntimeValueProvenance, string>> = {
  session_override: 'Session override',
  group_override: 'Group override',
  scenario_default: 'Scenario default',
  script: 'Script default',
  engine_default: 'Engine default',
}

/**
 * The run's own row (a test's runtime settings: the scenario's defaults, or
 * the launch's when it sent its own) on run surfaces: New Test, the Command
 * Center dialog, the queued preview, manifest, report and archive.
 */
export const RUN_DEFAULT_LABEL = 'Run default'

/** Continue on error that no layer states: on by the scenario policy (decision: on unless disabled). */
export const CONTINUE_ON_ERROR_POLICY_LABEL = 'Default'
