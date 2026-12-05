import type { ScenarioDataPoolBinding } from './dataPools'
import type { ScriptParameterDefinition } from './scripts'

export type InputLayer = 'scenario' | 'plan_entry' | 'run'

/** The layer that supplies a data need or raises an issue; 'script' is a data pool the script itself links. */
export type InputSourceLayer = InputLayer | 'script'

export type DataSourceKind = 'script' | 'data_pool' | 'live_table' | 'project_table' | 'missing'

/** The fields of one parameter a layer sets. name, type, scope, scope_id and random_algorithm are never overridable. */
export type ParameterPatch = Partial<Omit<ScriptParameterDefinition, 'name' | 'type' | 'scope' | 'scope_id' | 'random_algorithm'>>

/** parameter name -> patch (a group's parameter_overrides). */
export type ParameterOverrides = Record<string, ParameterPatch>

/** effective group name -> parameter name -> patch (plan entry, effective-inputs layers, the panel). */
export type GroupParameterOverrides = Record<string, ParameterOverrides>

export interface EffectiveDataNeed {
  alias: string
  columns?: string[]
  available_columns?: string[]
  source: DataSourceKind
  strategy?: string
  replaces_script_source?: boolean
  /** The DSL type of the script dataset a binding replaces ("data_pool" for a link). */
  replaced_source_type?: string
  layer?: InputSourceLayer
  pool_id?: string
  pool_name?: string
  project_table_id?: string
  reads_each_iteration?: boolean
  uses_table_steps?: boolean
  /** The live table behind a live need, at any layer. */
  live_table?: EffectiveLiveTableSummary
}

/** How a live table behind a data need behaves (scope run or project). */
export interface EffectiveLiveTableSummary {
  scope: string
  profile?: string
  seed_policy?: string
  end_mode?: string
  durability?: string
  output_pool_name?: string
  empty_policy?: string
  /** The groups whose scripts declare this live table. */
  declared_in_groups?: string[]
}

export interface EffectiveParameter {
  name: string
  script?: ScriptParameterDefinition
  effective: ScriptParameterDefinition
  overridden_fields?: Record<string, InputLayer>
}

export interface EffectiveInputsGroup {
  name: string
  group_index: number
  script_id: string
  script_name?: string
  script_version?: string
  revision?: string
  data: EffectiveDataNeed[]
  parameters: EffectiveParameter[]
}

export interface EffectiveInputsIssue {
  severity: 'error' | 'warning'
  code: string
  group?: string
  parameter?: string
  field?: string
  alias?: string
  layer?: InputSourceLayer
  message: string
}

export interface EffectiveInputsResponse {
  test_id?: string
  status?: string
  editable: boolean
  snapshot?: boolean
  fingerprint?: string
  groups: EffectiveInputsGroup[]
  issues?: EffectiveInputsIssue[]
}

export interface EffectiveInputsLayer {
  data_pools?: ScenarioDataPoolBinding[]
  parameter_overrides?: GroupParameterOverrides
}

/** Frozen disclosure-safe effective inputs recorded on a test manifest or archive provenance. */
export interface RunInputsSnapshot {
  captured_at?: string
  groups: EffectiveInputsGroup[]
  truncated?: boolean
}

export interface EffectiveInputsRequest {
  project_id?: string
  scenario_id?: string
  groups?: { name?: string; script_id: string; parameter_overrides?: ParameterOverrides }[]
  data_pools?: ScenarioDataPoolBinding[]
  plan_entry?: EffectiveInputsLayer
  run?: EffectiveInputsLayer
}
