import type { LoadStageDraft } from './loadModels'
import type { RuntimeSettingsOverride } from './runtimeSettings'
import type { ResolvedTransactionSLAPolicy } from './scripts'
import type { InputLayer } from './inputs'
import type { ActiveLoadLevel } from './metrics'
import type { JavaHostProfileSummary } from './system'

/** Shared load-group and generator-assignment contracts. */
export interface TestGroup {
  name: string
  script_id: string
  script_name: string
  protocol: string
  role?: 'load' | 'observer'
  /** Read-side resolved capture intent; absence does not establish coverage. */
  browser_document_capture_requested?: boolean
  vusers: number
  target_duration?: string
  effective_end_at?: string
  runtime_state?: 'scheduled' | 'running' | 'stopping' | 'ended' | string
  ended_at?: string
  ramp_up?: string
	ramp_down?: string
	start_offset?: string
  stages?: LoadStageDraft[]
  iterations?: number
  iteration_override?: number
  iteration_override_known?: boolean
  runtime_settings?: RuntimeSettingsOverride
  initialization?: 'at_runtime' | 'at_once'
  assignment?: GeneratorAssignmentSettings
	transaction_response_time_sla_ms?: number
  resolved_transaction_sla?: ResolvedTransactionSLAPolicy | null
  /** Read-side: the group's Appium script emits no per-step transaction
   *  (only its iteration), so the built-in transition SLA judges nothing. */
  no_device_transition_transactions?: boolean
  parameter_override_sources?: Record<string, Record<string, InputLayer>>
  replaced_script_sources?: string[]
  /** The DSL type of each data source a binding replaced, by lower-cased name. */
  replaced_script_source_types?: Record<string, string>
  /** Script datasets whose rows the test copied from the data pools they link. */
  linked_data_pools?: LinkedDataPoolUse[]
  /** Live tables the group's script declared when the test was created. */
  declared_live_tables?: DeclaredLiveTableUse[]
  /** The script's app file as this run uploaded it to its device cloud. */
  device_app?: { provider: string; ref: string; sha256: string }
  /** How many devices the group's list names, one VUser each; absent without a list. */
  device_count?: number
  /** The planned virtual users of an Appium group without a device list, one device each. */
  single_device_count?: number
  /** The device provider that list runs on; absent without a list. */
  device_provider?: string
  /** What the device provider said about those devices before the run; absent until it was asked. */
  device_availability?: GroupDeviceAvailability
  /** How the scenario's enabled-by-default continue-on-error policy resolved
   *  for this group, and which layer supplied the winning value. */
  continue_on_error?: ContinueOnErrorResolution
	active_stage?: ActiveLoadLevel
}

/**
 * A device group's availability check (pkg/api GroupDeviceAvailability). The
 * report's Device experience section shows what it could not tell
 * (availability_notes); an unavailable device fails the run with the reason.
 */
export interface GroupDeviceAvailability {
  /** not_known: the provider could not tell about a device; not_checked: it was not asked, or did not answer. */
  state: 'available' | 'unavailable' | 'not_known' | 'not_checked'
  reason?: string
  checked_at: string
  /** The answer per entry of the device list, in its order. */
  devices?: Array<{ state: 'available' | 'unavailable' | 'not_known'; reason?: string }>
  notes?: string[]
}

/** A script dataset whose rows a test copied from the data pool it links, when the test was created. */
/** A live table a group's script declared; overridden when a plan entry or run binding supplied the name. */
export interface DeclaredLiveTableUse {
  alias: string
  scope: string
  pool_id?: string
  pool_name?: string
  project_table_id?: string
  project_table_name?: string
  overridden?: boolean
  /** Derived from the script when the run was created (not set by a plan entry or run). */
  derived?: boolean
}

export interface LinkedDataPoolUse {
  dataset: string
  pool_id: string
  pool_name: string
  row_count: number
  columns: string[]
  /** Columns no copied row has a value for. */
  empty_columns?: string[]
  /** Fingerprint of the data pool's stored rows when the test copied them. */
  rows_revision?: string
}

/** ContinueOnErrorResolution explains how the scenario's enabled-by-default
 *  continue-on-error policy resolved for one script group. `conflict` marks a
 *  group whose effective value diverges from the scenario-level value. */
export interface ContinueOnErrorResolution {
  effective: boolean
  source: 'group' | 'scenario' | 'script' | 'scenario_default' | string
  scenario_value: boolean
  scenario_explicit: boolean
  conflict?: boolean
}

export interface JavaHostAssignmentSettings {
  profile_id: string
  preparation_ms: number
  run_lifetime_ms: number
}

export interface GeneratorAssignmentSettings {
  java_host?: JavaHostAssignmentSettings
  source_affinity?: string
  sharing_mode?: 'shared' | 'dedicated'
  mode?: 'inherit' | 'auto' | 'specific_hosts' | 'region_weighted' | 'load_zone_weighted'
  /** Restrict root-level automatic placement to one managed fleet pool. */
  pool_id?: string
  selected_targets?: string[]
  region_weights?: Record<string, number>
  load_zone_weights?: Record<string, number>
  shard_strategy?: 'capacity_weighted'
  required_labels?: Record<string, string>
  tolerate_generator_loss?: boolean
  /** Dedicated recovery spare budget charged to project and pool quotas. Zero disables reservation. */
  recovery_spare_vusers?: number
  /**
   * HA run continuity (test/scenario scope only). `continue` lets a successor
   * controller adopt the run if the execution leader is lost; omitted = fail.
   */
  failover_policy?: 'fail' | 'continue'
}

export interface JavaHostPlacementSummary {
  prepared_vusers?: number
  admitted_vusers?: number
  contract: string
  mode: string
  containment: string
  profile: JavaHostProfileSummary
  preparation_ms: number
  run_lifetime_ms: number
  max_hosts: number
  max_vusers: number
  reservation_id?: string
}

export interface GeneratorShardSummary {
  runtime_resource_claim?: import('./runtimeResources').RuntimeResourceClaim
  runtime_resource_admission?: import('./runtimeResources').RuntimeResourceAdmission
  java_host?: JavaHostPlacementSummary
  java_vm?: JavaVMShardOutcome
  group: string
  target: string
  vusers: number
  shard_strategy?: 'capacity_weighted'
}

/** How a generator staged a Java group that asked for shared JVMs. */
export interface JavaVMShardOutcome {
  mode: 'shared' | 'dedicated'
  /** Stable code explaining a fallback to one JVM per VUser. */
  reason?: string
  jvms?: number
  vusers_per_jvm?: number
  warnings?: string[]
}

export interface ScenarioFootprint {
  total_vusers: number
  duration: string
  complexity_score: number
  estimated_cpu_cores: number
  estimated_memory_mb: number
  estimated_network_mbps: number
}

export interface AssignmentRecommendation {
  mode: 'auto' | 'specific_hosts' | 'region_weighted' | 'load_zone_weighted'
  available_targets?: string[]
  recommended_targets?: string[]
  available_regions?: string[]
  available_labels?: Record<string, string[]>
  region_weights?: Record<string, number>
  summary?: string
  warnings?: string[]
}
