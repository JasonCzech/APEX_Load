import type { ObjectActivitySummary } from './objectActivity'
import type { AuthoringHealth } from './authoring'
import type { ScenarioDataPoolBinding } from './dataPools'
import type { GoalConfig, ScenarioMode } from './goals'
import type { LoadStageDraft } from './loadModels'
import type { RuntimeSettingsOverride } from './runtimeSettings'
import type { ScenarioSchedule } from './scheduling'
import type { ScriptDefinition } from './scripts'
import type { GeneratorAssignmentSettings } from './testConfiguration'
import type { EffectiveInputsIssue, ParameterOverrides } from './inputs'
import type { JointEvidenceProjection } from './jointEvidence'
import type { TrafficProfile } from './trafficProfiles'

export interface LibraryAssignment {
  application: { id: string; name: string } | null
  releases: Array<ReleaseRef & { archived_at?: string }>
  revision: number
}

export interface ReleaseRef {
  id: string
  name: string
  application_id: string
}

export interface ScenarioRef {
  id: string
  name: string
}

export interface ScriptAuthoringProjection {
  projection_version: 'apexload.script_authoring.v1'
  id: string
  project_id: string
  folder_id: string | null
  content_revision: string
  script: ScriptDefinition
  library_placement: { application_id: string | null; release_ids: string[] }
}

// The immutable server document and its actual strong ETag are one authority.
// Editable drafts must never receive a freshly fetched token on their own.
export interface ScriptAuthoringBaseline {
  projection: ScriptAuthoringProjection
  etag: string
}

// The canonical scenario authoring document: persisted authored fields only,
// with groups and data-pool bindings in the update request's field names.
export interface ScenarioAuthoringDocument {
  id: string
  ref_key?: string
  name: string
  project_id: string
  duration: string
  groups: Array<Record<string, unknown> & { script_id: string; vusers: number }>
  data_pools: Array<Record<string, unknown> & { pool_id: string; alias: string }>
  /** Read-only: the stored runtime rows this controller cannot use (each reads as no runtime settings above). */
  runtime_settings_issues?: string[]
  [field: string]: unknown
}

export interface ScenarioAuthoringProjection {
  projection_version: 'apexload.scenario_authoring.v1'
  id: string
  project_id: string
  content_revision: string
  scenario: ScenarioAuthoringDocument
  library_placement: { application_id: string | null; release_ids: string[] }
  monitor_selection: { sources: Array<{ source_id: string; required: boolean }> }
}

// A scenario baseline pairs the immutable server document with its strong
// ETag, exactly as for scripts.
export interface ScenarioAuthoringBaseline {
  projection: ScenarioAuthoringProjection
  etag: string
}

/** A durable review session exists; this is not a library save or approval. */
export interface ScriptApprovalQueued {
  sessionId: string
  name: string
  projectId: string
  folderId: string | null
}

export interface ScriptSaveOptions {
  /** The editor's document changed while the save was in flight; retainedDraft carries the change. */
  laterEdits?: boolean
  /** The source the editor was opened from took the save (an archive review), and the editor returned there. */
  returnedToSource?: boolean
  /** The editor goes on working on the saved script (a guided repair, Save and debug): a page hosting it keeps it open. */
  keepAuthoringOpen?: boolean
  configureSecrets?: boolean
  retainedDraft?: ScriptDefinition
  retainedJsonText?: string
  retainedCreatedSecretNames?: string[]
}

export interface StoredScript {
  content_revision?: string
  authoring_projection?: ScriptAuthoringProjection
  archived_at?: string
  activity?: ObjectActivitySummary
  id: string
  ref_key?: string
  name: string
  protocol: string
  version: string
  project_id?: string
  folder_id?: string | null
  created_at: string
  scenario_count?: number
  associated_scenarios?: ScenarioRef[]
  library_assignment?: LibraryAssignment
  associated_releases?: ReleaseRef[]
  scenario_run_releases?: ReleaseRef[]
  last_run_at?: string
  authoring_health?: AuthoringHealth
  script?: ScriptDefinition
}

export interface StoredScenario {
  content_revision?: string
  authoring_projection?: ScenarioAuthoringProjection
  archived_at?: string
  activity?: ObjectActivitySummary
  termination_mode?: 'duration' | 'iterations'
  id: string
  ref_key?: string
  name: string
  workload_shape_id?: string
  project_id?: string
  duration: string
  start_delay?: string
  scenario_mode?: ScenarioMode
  script_shakeout?: boolean
  resource_baseline?: boolean
  assignment?: GeneratorAssignmentSettings
  goal_config?: GoalConfig
  traffic_profile?: TrafficProfile
  runtime_settings?: RuntimeSettingsOverride
  joint_evidence?: JointEvidenceProjection
  telemetry_acceptance_policy_id?: string
  telemetry_budget_policy_id?: string
  scripts: Array<{
    order: number
    name?: string
    script_id: string
    script_name?: string
    protocol?: string
    role?: 'load' | 'observer'
    /** 0 for a group with a device list: the list sizes it (storedScenarioAsRun). */
    vusers: number
    /** Set by storedScenarioAsRun, never stored: how many devices the group's list names. */
    device_count?: number
    /** Set by storedScenarioAsRun: an Appium group of one VUser and no device list. */
    single_device?: boolean
    /** Set by storedScenarioAsRun beside single_device: the group's own load stages, which its one device does not run. */
    single_device_stages?: LoadStageDraft[]
    ramp_up?: string
		ramp_down?: string
		start_offset?: string
    stages?: LoadStageDraft[]
    iterations?: number
    runtime_settings?: RuntimeSettingsOverride
    initialization?: 'at_runtime' | 'at_once'
    assignment?: GeneratorAssignmentSettings
		transaction_response_time_sla_ms?: number
    parameter_overrides?: ParameterOverrides
  }>
  schedules?: ScenarioSchedule[]
  data_pools?: ScenarioDataPoolBinding[]
  input_warnings?: EffectiveInputsIssue[]
  created_at: string
  updated_at: string
  script_count: number
  result_count?: number
  library_assignment?: LibraryAssignment
  associated_releases?: ReleaseRef[]
  last_run_test_id?: string
  last_run_at?: string
  last_run_ended_at?: string
  /** Stored runtime settings rows this controller cannot use (undecodable, or naming an override path it does not know). The scenario cannot run until its runtime settings are saved again. */
  runtime_settings_issues?: string[]
}
