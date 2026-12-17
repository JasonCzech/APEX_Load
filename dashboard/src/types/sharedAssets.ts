/** One scenario's binding of a data pool or project live table. */
export interface SharedAssetScenarioUse {
  id: string
  name: string
  alias: string
  archived?: boolean
}

/** One script that uses a shared asset. */
export interface SharedAssetScriptUse {
  id: string
  name: string
  archived?: boolean
}

/** One script dataset that links a data pool. */
export interface SharedAssetDataPoolScriptUse extends SharedAssetScriptUse {
  /** The script's dataset name for the link. */
  dataset: string
  /** Columns read by the script from this dataset. */
  read_columns?: string[]
}

/** Where a correlation rule set was learned, and the scripts it was applied to (copies). */
export interface SharedAssetRulesetUse {
  learned_from?: SharedAssetScriptUse
  applied_to: SharedAssetScriptUse[]
}

/** The kinds a usage read can ask for (?include=). */
export type SharedAssetUsageKind = 'data_pools' | 'live_tables' | 'object_repositories' | 'correlation_rulesets'

/**
 * What uses each of a project's shared assets, keyed by asset id
 * (GET /projects/{id}/shared-asset-usage). Only the kinds asked for are present.
 */
export interface SharedAssetUsage {
  project_id: string
  data_pools?: Record<string, SharedAssetScenarioUse[]>
  /** Scripts whose datasets link each data pool; present with data_pools. */
  data_pool_scripts?: Record<string, SharedAssetDataPoolScriptUse[]>
  live_tables?: Record<string, SharedAssetScenarioUse[]>
  /** Script datasets that link each project live table. Present when live_tables is. */
  live_table_scripts?: Record<string, SharedAssetDataPoolScriptUse[]>
  object_repositories?: Record<string, SharedAssetScriptUse[]>
  correlation_rulesets?: Record<string, SharedAssetRulesetUse>
}
