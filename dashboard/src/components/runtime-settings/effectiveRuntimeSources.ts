import type { TestRunManifest } from '../../types'
import type { ScriptConfig } from '../../types/scripts'
import type { TestGroup } from '../../types/testConfiguration'
import type { EffectiveRuntimeGroupSource, StoredRuntimeRow } from './effectiveRuntimeSummaryModel'

// Where the read-only runtime views take their override rows from. A run's
// group rows and its run-level row are read from ONE configuration snapshot,
// so a group row is never laid over a run-level row from a different moment.

export interface EffectiveRuntimeSources {
  groups: EffectiveRuntimeGroupSource[]
  scenarioRow?: StoredRuntimeRow
  /** True when the rows come from the run's immutable initial configuration (what started). */
  immutable: boolean
}

/** The group sources of stored test groups (a run snapshot, manifest configuration or archive provenance). */
export function effectiveRuntimeGroupSources(groups: readonly TestGroup[] | undefined): EffectiveRuntimeGroupSource[] {
  return (groups ?? []).map(group => ({
    name: group.name,
    protocol: group.protocol,
    row: group.runtime_settings,
    iterations: group.iterations,
    iterationOverride: group.iteration_override,
    iterationOverrideKnown: group.iteration_override_known,
    continueOnError: group.continue_on_error,
  }))
}

/**
 * Each group's script layer as the manifest recorded it (the script's own config before
 * overrides), by group name. Runs recorded before the manifest carried it have none, and
 * their views say the script values were not recorded.
 */
export function manifestScriptConfigs(manifest: TestRunManifest | null | undefined): Map<string, ScriptConfig> {
  const configs = new Map<string, ScriptConfig>()
  for (const script of manifest?.scripts ?? []) {
    if (script.script_config) configs.set(script.group_name, script.script_config)
  }
  return configs
}

/** The group sources with the script layer the manifest recorded for each, where it did. */
export function withManifestScriptConfigs(groups: readonly EffectiveRuntimeGroupSource[], manifest: TestRunManifest | null | undefined): EffectiveRuntimeGroupSource[] {
  const configs = manifestScriptConfigs(manifest)
  return groups.map(group => {
    const scriptConfig = configs.get(group.name)
    return scriptConfig ? { ...group, scriptConfig } : group
  })
}

/**
 * The manifest's rows: its immutable initial configuration when preserved (what the run started
 * with), otherwise its current configuration. An older configuration that carries no groups falls
 * back to the manifest's script list, which the backend builds from the CURRENT groups, so the
 * run-level row then comes from the current configuration too (never an initial run row under
 * current group rows).
 */
export function effectiveRuntimeSourcesFromManifest(manifest: TestRunManifest): EffectiveRuntimeSources {
  const immutable = manifest.initial_configuration_provenance?.immutable === true
  const config = immutable ? manifest.initial_configuration : manifest.current_configuration
  if (config?.groups && config.groups.length > 0) {
    return { groups: withManifestScriptConfigs(effectiveRuntimeGroupSources(config.groups), manifest), scenarioRow: config.runtime_settings, immutable }
  }
  if (!manifest.scripts || manifest.scripts.length === 0) {
    return { groups: [], scenarioRow: config?.runtime_settings, immutable }
  }
  const groups = manifest.scripts.map(script => ({
    name: script.group_name,
    protocol: script.protocol,
    row: script.runtime_settings,
    iterations: script.iterations,
    continueOnError: script.continue_on_error,
    ...(script.script_config ? { scriptConfig: script.script_config } : {}),
  }))
  return { groups, scenarioRow: manifest.current_configuration?.runtime_settings, immutable: false }
}
