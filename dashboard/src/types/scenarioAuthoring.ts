import type { ParameterOverrides } from './inputs'
import type { GoalConfig, ScenarioMode } from './goals'
import type { LoadStageDraft } from './loadModels'
import type { RuntimeSettingsOverride, ScenarioRuntimeSettingsDraft } from './runtimeSettings'
import type { GeneratorAssignmentSettings } from './testConfiguration'
import type { JointEvidenceProjection } from './jointEvidence'
import type { TrafficProfile } from './trafficProfiles'

export type ScenarioWizardStep = 'scripts' | 'source' | 'run' | 'data' | 'review'
export type ScenarioSourceMode = 'shape' | 'existing' | 'traffic_profile' | 'csv_driven'
export type ScenarioStartChoice = ScenarioSourceMode | 'goal' | ''

export interface ScenarioFormState {
  termination_mode?: 'duration' | 'iterations'
  name: string
  duration: string
  /** Preserved even though start delay is not currently exposed by this editor. */
  start_delay: string
  groups: ScenarioFormGroup[]
  scenario_mode: ScenarioMode
  script_shakeout: boolean
  resource_baseline: boolean
  goal_config?: GoalConfig
  traffic_profile?: TrafficProfile
  /** The joint evidence every run of the scenario captures; absent is none. */
  joint_evidence?: JointEvidenceProjection
  /** The telemetry acceptance policy every run of the scenario is judged by; absent is the project's default. */
  telemetry_acceptance_policy_id?: string
  /** The telemetry budget policy that sets the live budgets of every run of the scenario; absent is the system threshold settings. */
  telemetry_budget_policy_id?: string
  /**
   * The scenario-wide runtime defaults, as stored. Every editor writes this
   * canonical override directly (AUTH-3): there are no flat display mirrors.
   */
  runtime_settings?: RuntimeSettingsOverride
  assignment?: GeneratorAssignmentSettings
  /**
   * The saved scenario a copy was made from. Saving the copy sends it, so the
   * server keeps the source's stored credentials behind the copied masks.
   */
  source_scenario_id?: string
  /**
   * Why the stored scenario-wide runtime row cannot be used (the server's
   * runtime_settings_issues entry for it); it reads as no runtime settings.
   */
  stored_runtime_issue?: string
  /** Saving sends an explicit empty row, replacing (discarding) the unusable stored one. */
  discard_stored_runtime?: boolean
}

export interface ScenarioFormGroup {
  name: string
  script_id: string
  role?: 'load' | 'observer'
  vusers: number
  /** How many devices the group's effective device list names (resolveDeviceGroup); absent without one. */
  deviceCount?: number
  /** An Appium group of one VUser and no device list (resolveDeviceGroup). */
  singleDevice?: boolean
  /** Why the stages of a group of one device are not finished, so they still show (resolveDeviceGroup). */
  singleDeviceStagesProblem?: string
  ramp_up: string
	ramp_down: string
	start_offset?: string
  stages: LoadStageDraft[]
  iterations?: number
  initialization: 'at_runtime' | 'at_once'
  /** Per-group runtime overrides layered over the scenario-wide defaults. */
  runtimeSettings?: ScenarioRuntimeSettingsDraft
  assignment?: GeneratorAssignmentSettings
	transactionResponseTimeSlaMs?: number
  parameterOverrides?: ParameterOverrides
  /** The script the overrides were written for; overrides for another script are dropped. */
  parameterOverridesScriptId?: string
  /** Why this group's stored runtime row cannot be used; it reads as no runtime settings. */
  storedRuntimeIssue?: string
  /** Saving sends an explicit empty row, replacing (discarding) the unusable stored one. */
  discardStoredRuntime?: boolean
}
