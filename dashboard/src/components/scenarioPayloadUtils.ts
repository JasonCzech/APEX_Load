import { normalizeMetricSlaConfig } from './metricSlaModel'
import { normalizeGoalCalibrationHeadroom } from './goalCalibrationModel'
import type { GoalCalibrationConfig } from '../types/goals'
import type { JointEvidenceProjection } from '../types/jointEvidence'
import type { RunAnalysisPolicySelections } from './analysisPolicies/runPolicySelection'
import type { MonitorBinding } from '../types/runMonitoring'
import { GeneratorAssignmentSettings, GoalConfig, ParameterOverrides, ScenarioDataPoolBinding, ScenarioDraftGroup, ScenarioMode, TrafficProfile } from '../types'
import { normalizeRequiredLabels } from './assignmentLabels'
import { isPartialRuntimeDraft, legacyRuntimeOverridePayload, partialRuntimeOverrideFromDraft, type RuntimeOverridePayload } from './runtimeSettingsModel'
import { ScenarioRuntimeSettings } from './scenarioDraftUtils'

export type ScenarioGroupPayload = {
  name?: string
  script_id: string
  revision_source_group_index?: number
  revision_new_group?: boolean
  role?: 'load' | 'observer'
  vusers: number
  ramp_up?: string
	ramp_down?: string
	start_offset?: string
  stages?: Array<{
    name?: string
    type: 'ramp_up' | 'hold' | 'ramp_down' | string
    duration: string
  termination_mode?: 'duration' | 'iterations'
    target_vusers?: number
    target_tps?: number
    warmup?: boolean
  }>
  iterations?: number
  initialization: ScenarioDraftGroup['initialization']
  runtime_settings?: ScenarioUpsertPayload['runtime_settings']
  assignment?: GeneratorAssignmentSettings
	transaction_response_time_sla_ms?: number
  parameter_overrides?: ParameterOverrides
}

export type ScenarioUpsertPayload = {
  name: string
  project_id?: string
  workload_shape_id?: string
  duration: string
  termination_mode?: 'duration' | 'iterations'
  start_delay?: string
  scenario_mode: ScenarioMode
  script_shakeout: boolean
  resource_baseline: boolean
  assignment?: GeneratorAssignmentSettings
  groups: ScenarioGroupPayload[]
  goal_config?: GoalConfig
  traffic_profile?: TrafficProfile
  joint_evidence?: JointEvidenceProjection
  telemetry_acceptance_policy_id?: string
  telemetry_budget_policy_id?: string
  runtime_settings?: RuntimeOverridePayload
  data_pools?: ScenarioDataPoolBinding[]
  /** A copy's source scenario: a create keeps its stored credentials behind the copied masks. */
  source_scenario_id?: string
}

export type CreateTestPayload = {
  analysis_policy_selections?: RunAnalysisPolicySelections
  monitor_bindings?: MonitorBinding[]
  name?: string
  duration: string
  termination_mode?: 'duration' | 'iterations'
  start_delay?: string
  application_id?: string
  release_id?: string
  scenario_id?: string
  revision_source_test_id?: string
  project_id?: string
  folder_id?: string | null
  scenario_mode: ScenarioMode
  script_shakeout: boolean
  resource_baseline: boolean
  assignment?: GeneratorAssignmentSettings
  script_id?: string
  vusers?: number
  ramp_up?: string
  ramp_down?: string
  initialization?: ScenarioDraftGroup['initialization']
  groups?: ScenarioGroupPayload[]
  goal_config?: GoalConfig
  traffic_profile?: TrafficProfile
  joint_evidence?: JointEvidenceProjection
  telemetry_acceptance_policy_id?: string
  telemetry_budget_policy_id?: string
  runtime_settings?: ScenarioUpsertPayload['runtime_settings']
  data_pools?: ScenarioDataPoolBinding[]
  elk_capture?: { connection_id: string }
  dynatrace_capture?: { connection_id: string }
}

type ScenarioPayloadInput = {
  duration: string
  termination_mode?: 'duration' | 'iterations'
  startDelay: string
  scenarioMode: ScenarioMode
  scriptShakeout: boolean
  resourceBaseline: boolean
  assignment?: GeneratorAssignmentSettings
  groups: ScenarioDraftGroup[]
  goalConfig: GoalConfig
  runtimeSettings: ScenarioRuntimeSettings
  trafficProfile?: TrafficProfile
  jointEvidence?: JointEvidenceProjection
  /** A chosen telemetry acceptance policy ID, or project_default; absent uses the default (or inherits). */
  telemetryAcceptancePolicyId?: string
  /** A chosen telemetry budget policy ID, or project_default; absent uses the system threshold settings (or inherits). */
  telemetryBudgetPolicyId?: string
}

type ScenarioUpsertPayloadInput = ScenarioPayloadInput & {
  name: string
  projectId?: string
  workloadShapeId?: string
  sourceScenarioId?: string
  /**
   * The editor discards the scenario's unusable stored runtime row: without
   * runtime settings of its own the save sends an empty row, which replaces
   * it (a save that sends no row keeps the stored row).
   */
  discardStoredRuntimeSettings?: boolean
}

type CreateTestPayloadInput = ScenarioPayloadInput & {
  analysisPolicySelections?: RunAnalysisPolicySelections
  monitorBindings?: MonitorBinding[]
  name?: string
  applicationId?: string
  releaseId?: string
  scenarioId?: string
  revisionSourceTestId?: string
  /** Private source presence; never emitted as an API field. */
  sourceGoalConfigPresent?: boolean
  sourceRuntimeSettingsPresent?: boolean
  sourceStartDelayPresent?: boolean
  projectId?: string
  folderId?: string | null
  dataPools?: ScenarioDataPoolBinding[]
  elkConnectionId?: string
  dynatraceConnectionId?: string
}

export function buildScenarioGroupPayloads(groups: ScenarioDraftGroup[]): ScenarioGroupPayload[] {
  return groups.map((group) => {
    const payload: ScenarioGroupPayload = {
      script_id: group.scriptId,
      // The controller sizes a device group from its list as it is then.
      vusers: group.deviceCount ? 0 : group.vusers,
      initialization: group.initialization,
    }

    if (group.revisionSourceGroupIndex !== undefined) {
      payload.revision_source_group_index = group.revisionSourceGroupIndex
    }
    if (group.revisionNewGroup) {
      payload.revision_new_group = true
    }

    if (group.name) {
      payload.name = group.name
    }

		if (group.transactionResponseTimeSlaMs !== undefined) {
			payload.transaction_response_time_sla_ms = group.transactionResponseTimeSlaMs
		}

    // A device group without a role observes, so a load one has to say so.
    if (group.role && (group.role !== 'load' || group.deviceCount)) {
      payload.role = group.role
    }

    if (group.rampUp) {
      payload.ramp_up = group.rampUp
    }

		if (group.rampDown) {
			payload.ramp_down = group.rampDown
		}

		if (group.startOffset) {
			payload.start_offset = group.startOffset
		}

    if (group.stages && group.stages.length > 0) {
      payload.stages = group.stages
        .map(stage => ({
          ...(stage.name ? { name: stage.name } : {}),
          type: stage.type,
          duration: stage.duration,
          ...(stage.target_vusers !== undefined ? { target_vusers: Number(stage.target_vusers) } : {}),
          ...(stage.target_tps !== undefined ? { target_tps: Number(stage.target_tps) } : {}),
          ...((stage as { warmup?: boolean }).warmup ? { warmup: true } : {}),
        }))
    }

    if (group.iterations !== undefined && group.iterationPayloadSource !== 'runtime') {
      payload.iterations = Number(group.iterations) // runtime-row-v1-write: the group's compact iterations, not a row
    }

    if (group.runtimeSettings) {
      const runtimeSettings = buildRuntimeSettingsPayload(group.runtimeSettings)
      if (runtimeSettings) {
        payload.runtime_settings = runtimeSettings
      }
    }
    // An empty row replaces the group's unusable stored row; sending none keeps it.
    if (group.discardStoredRuntimeSettings && payload.runtime_settings === undefined) {
      payload.runtime_settings = {}
    }

    const assignment = buildGroupAssignmentPayload(group.assignment)
    if (assignment) {
      payload.assignment = assignment
    }
    if (
      group.parameterOverrides
      && Object.keys(group.parameterOverrides).length > 0
      && (!group.parameterOverridesScriptId || group.parameterOverridesScriptId === group.scriptId)
    ) {
      payload.parameter_overrides = structuredClone(group.parameterOverrides)
    }

    return payload
  })
}

export function buildGroupAssignmentPayload(assignment?: GeneratorAssignmentSettings): GeneratorAssignmentSettings | undefined {
	if (!assignment?.mode && !assignment?.required_labels && !assignment?.tolerate_generator_loss && !assignment?.java_host) return undefined
	const requiredLabels = normalizeRequiredLabels(assignment.required_labels)
	if (assignment.mode === 'inherit') {
		return assignment.java_host ? { mode: 'inherit', java_host: { ...assignment.java_host } } : undefined
	}
	const lossTolerance = { ...(assignment.tolerate_generator_loss ? { tolerate_generator_loss: true } : {}), ...(assignment.java_host ? { java_host: { ...assignment.java_host } } : {}) }
	if (assignment.mode === 'specific_hosts') {
		const selectedTargets = normalizeSelectedTargets(assignment.selected_targets)
		return {
			mode: 'specific_hosts',
			selected_targets: selectedTargets,
			...(selectedTargets.length > 1 ? { shard_strategy: 'capacity_weighted' as const } : {}),
			...(requiredLabels ? { required_labels: requiredLabels } : {}),
			...lossTolerance,
		}
	}
	if (assignment.mode === 'region_weighted' && assignment.region_weights) {
		return {
			mode: 'region_weighted',
			region_weights: { ...assignment.region_weights },
			...(requiredLabels ? { required_labels: requiredLabels } : {}),
			...lossTolerance,
		}
	}
	if (assignment.mode === 'load_zone_weighted' && assignment.load_zone_weights) {
		return {
			mode: 'load_zone_weighted',
			load_zone_weights: { ...assignment.load_zone_weights },
			...(requiredLabels ? { required_labels: requiredLabels } : {}),
			...lossTolerance,
		}
	}
	if (assignment.mode === 'auto' || requiredLabels || assignment.tolerate_generator_loss || assignment.java_host) {
		return {
			mode: 'auto',
			...(requiredLabels ? { required_labels: requiredLabels } : {}),
			...lossTolerance,
		}
	}
  return undefined
}

function buildRootAssignmentPayload(assignment?: GeneratorAssignmentSettings): GeneratorAssignmentSettings {
  const requiredLabels = normalizeRequiredLabels(assignment?.required_labels)
  const lossTolerance = {
    ...(assignment?.tolerate_generator_loss ? { tolerate_generator_loss: true } : {}),
    // Only the non-default value is sent, so fail-policy payloads are unchanged.
    ...(assignment?.failover_policy === 'continue' ? { failover_policy: 'continue' as const } : {}),
    ...(assignment?.recovery_spare_vusers !== undefined ? { recovery_spare_vusers: assignment?.recovery_spare_vusers } : {}),
  }
  const pool = assignment?.pool_id?.trim() ? { pool_id: assignment.pool_id.trim() } : {}
  if (assignment?.mode === 'specific_hosts') {
    const selectedTargets = normalizeSelectedTargets(assignment.selected_targets)
    return {
      mode: 'specific_hosts',
      selected_targets: selectedTargets,
      ...(selectedTargets.length > 1 ? { shard_strategy: 'capacity_weighted' as const } : {}),
      ...(requiredLabels ? { required_labels: requiredLabels } : {}),
      ...pool,
      ...lossTolerance,
    }
  }
  if (assignment?.mode === 'region_weighted' && assignment.region_weights) {
    return { mode: 'region_weighted', region_weights: assignment.region_weights, ...(requiredLabels ? { required_labels: requiredLabels } : {}), ...pool, ...lossTolerance }
  }
  if (assignment?.mode === 'load_zone_weighted' && assignment.load_zone_weights) {
    return { mode: 'load_zone_weighted', load_zone_weights: assignment.load_zone_weights, ...(requiredLabels ? { required_labels: requiredLabels } : {}), ...pool, ...lossTolerance }
  }
  return { mode: 'auto', ...(requiredLabels ? { required_labels: requiredLabels } : {}), ...pool, ...lossTolerance }
}

function normalizeSelectedTargets(targets?: string[]) {
  return Array.from(new Set((targets || []).map(target => target.trim()).filter(Boolean)))
}


// The calibration a scenario saves: its receipts as stored, a headroom the
// controller accepts (0-200%; dropped when not a number) and a mode it
// validates ("" and "auto" both mean auto).
function goalCalibrationPayload(calibration: GoalCalibrationConfig): GoalCalibrationConfig {
  const payload = structuredClone(calibration)
  const headroom = normalizeGoalCalibrationHeadroom(payload.headroom_pct)
  if (headroom === undefined) delete payload.headroom_pct
  else payload.headroom_pct = headroom
  if (payload.pre_run_mode !== undefined && !['', 'auto', 'always', 'disabled'].includes(payload.pre_run_mode)) payload.pre_run_mode = 'auto'
  return payload
}

export function buildGoalConfigPayload(scenarioMode: ScenarioMode, goalConfig: GoalConfig = {}): GoalConfig | undefined {
  const hasValue = (value: number | undefined) => value !== undefined && value !== null
  // Guardrails are authored configuration in both modes. Runtime mode decides
  // their execution behavior; changing the workload must not erase the receipt.
  const payload: GoalConfig = {
    ...(goalConfig.monitor_rules !== undefined ? { monitor_rules: structuredClone(goalConfig.monitor_rules) } : {}),
    // An explicit allow-list: without this entry metric SLAs would be dropped on save.
    ...(normalizeMetricSlaConfig(goalConfig.metric_slas) ? { metric_slas: normalizeMetricSlaConfig(goalConfig.metric_slas) } : {}),
    ...(hasValue(goalConfig.transaction_response_time_sla_ms) ? { transaction_response_time_sla_ms: goalConfig.transaction_response_time_sla_ms } : {}),
    ...(hasValue(goalConfig.p95_latency_ms) ? { p95_latency_ms: goalConfig.p95_latency_ms } : {}),
    ...(hasValue(goalConfig.max_error_pct) ? { max_error_pct: goalConfig.max_error_pct } : {}),
    ...(hasValue(goalConfig.max_avg_server_processing_ms) ? { max_avg_server_processing_ms: goalConfig.max_avg_server_processing_ms } : {}),
    ...(hasValue(goalConfig.max_avg_transfer_ms) ? { max_avg_transfer_ms: goalConfig.max_avg_transfer_ms } : {}),
    ...(hasValue(goalConfig.max_error_count) ? { max_error_count: goalConfig.max_error_count } : {}),
    ...(hasValue(goalConfig.max_lcp_ms) ? { max_lcp_ms: goalConfig.max_lcp_ms } : {}),
    ...(hasValue(goalConfig.max_inp_ms) ? { max_inp_ms: goalConfig.max_inp_ms } : {}),
    ...(hasValue(goalConfig.max_cls) ? { max_cls: goalConfig.max_cls } : {}),
    ...(hasValue(goalConfig.max_throttled_requests) ? { max_throttled_requests: goalConfig.max_throttled_requests } : {}),
    ...(hasValue(goalConfig.max_end_to_end_latency_ms) ? { max_end_to_end_latency_ms: goalConfig.max_end_to_end_latency_ms } : {}),
    ...(hasValue(goalConfig.max_partition_skew_pct) ? { max_partition_skew_pct: goalConfig.max_partition_skew_pct } : {}),
    ...(hasValue(goalConfig.max_redelivery_rate_pct) ? { max_redelivery_rate_pct: goalConfig.max_redelivery_rate_pct } : {}),
    ...(hasValue(goalConfig.max_dead_letter_rate_pct) ? { max_dead_letter_rate_pct: goalConfig.max_dead_letter_rate_pct } : {}),
    ...(hasValue(goalConfig.max_llm_p95_ttft_ms) ? { max_llm_p95_ttft_ms: goalConfig.max_llm_p95_ttft_ms } : {}),
    ...(hasValue(goalConfig.max_llm_p95_tpot_ms) ? { max_llm_p95_tpot_ms: goalConfig.max_llm_p95_tpot_ms } : {}),
    ...(hasValue(goalConfig.min_llm_output_tokens_per_sec) ? { min_llm_output_tokens_per_sec: goalConfig.min_llm_output_tokens_per_sec } : {}),
    ...(hasValue(goalConfig.min_llm_goodput_pct) ? { min_llm_goodput_pct: goalConfig.min_llm_goodput_pct } : {}),
    ...(hasValue(goalConfig.max_llm_throttle_rate_pct) ? { max_llm_throttle_rate_pct: goalConfig.max_llm_throttle_rate_pct } : {}),
    ...(hasValue(goalConfig.llm_slo_ttft_ms) ? { llm_slo_ttft_ms: goalConfig.llm_slo_ttft_ms } : {}),
    ...(hasValue(goalConfig.llm_slo_tpot_ms) ? { llm_slo_tpot_ms: goalConfig.llm_slo_tpot_ms } : {}),
    ...(hasValue(goalConfig.llm_slo_e2e_ms) ? { llm_slo_e2e_ms: goalConfig.llm_slo_e2e_ms } : {}),
    ...(goalConfig.transaction_rules !== undefined ? { transaction_rules: structuredClone(goalConfig.transaction_rules) } : {}),
    ...(goalConfig.early_stop !== undefined ? { early_stop: structuredClone(goalConfig.early_stop) } : {}),
    ...(scenarioMode === 'goal_oriented' && goalConfig.calibration !== undefined ? { calibration: goalCalibrationPayload(goalConfig.calibration) } : {}),
    ...(goalConfig.workload_shape_config !== undefined ? { workload_shape_config: structuredClone(goalConfig.workload_shape_config) } : {}),
    ...(goalConfig.stop_on_sla_breach !== undefined ? { stop_on_sla_breach: goalConfig.stop_on_sla_breach } : {}),
    ...(goalConfig.stop_on_max_errors !== undefined ? { stop_on_max_errors: goalConfig.stop_on_max_errors } : {}),
    ...(goalConfig.sla_breach_window !== undefined ? { sla_breach_window: goalConfig.sla_breach_window } : {}),
    ...(scenarioMode === 'goal_oriented' && hasValue(goalConfig.target_average_tps) ? { target_average_tps: goalConfig.target_average_tps } : {}),
    ...(scenarioMode === 'goal_oriented' && hasValue(goalConfig.min_vusers) ? { min_vusers: goalConfig.min_vusers } : {}),
    ...(scenarioMode === 'goal_oriented' && hasValue(goalConfig.max_vusers) ? { max_vusers: goalConfig.max_vusers } : {}),
  }
  return Object.keys(payload).length ? payload : undefined
}

/**
 * The runtime_settings request body for a draft. A partial draft (any edit made
 * through the runtime settings model) sends only the paths it lists, with
 * override_fields, so the backend applies just those paths onto each group's
 * script settings. A draft nobody edited keeps its exact v1 body.
 */
export function buildRuntimeSettingsPayload(runtimeSettings: ScenarioRuntimeSettings): ScenarioUpsertPayload['runtime_settings'] | undefined {
  if (isPartialRuntimeDraft(runtimeSettings)) {
    const partial = partialRuntimeOverrideFromDraft(runtimeSettings)
    return partial ? structuredClone(partial) as RuntimeOverridePayload : undefined
  }
  return legacyRuntimeOverridePayload(runtimeSettings)
}


// One canonical execution contract for scenario saves, new runs and revisions.
// Snapshot nested values so edits cannot mutate a submitted or validated payload.
export function buildScenarioExecutionPayload(input: ScenarioPayloadInput & { dataPools?: ScenarioDataPoolBinding[] }): Omit<ScenarioUpsertPayload, 'name' | 'project_id' | 'workload_shape_id'> {
 const goal = buildGoalConfigPayload(input.scenarioMode, input.goalConfig)
 const runtime = buildRuntimeSettingsPayload(input.runtimeSettings)
 return structuredClone({
  duration: input.duration,
  ...(input.termination_mode ? { termination_mode: input.termination_mode } : {}),
  scenario_mode: input.scenarioMode,
  script_shakeout: input.scriptShakeout,
  resource_baseline: input.resourceBaseline,
  assignment: buildRootAssignmentPayload(input.assignment),
  groups: buildScenarioGroupPayloads(input.groups),
  ...(input.startDelay ? {start_delay: input.startDelay} : {}),
  ...(goal ? {goal_config: goal} : {}),
  ...(runtime ? {runtime_settings: runtime} : {}),
  ...(input.trafficProfile ? {traffic_profile: input.trafficProfile} : {}),
  ...(input.jointEvidence ? {joint_evidence: input.jointEvidence} : {}),
  ...(input.telemetryAcceptancePolicyId?.trim() ? {telemetry_acceptance_policy_id: input.telemetryAcceptancePolicyId.trim()} : {}),
  ...(input.telemetryBudgetPolicyId?.trim() ? {telemetry_budget_policy_id: input.telemetryBudgetPolicyId.trim()} : {}),
  ...(input.dataPools !== undefined ? {data_pools: input.dataPools} : {}),
 })
}

export function buildScenarioUpsertPayload(input: ScenarioUpsertPayloadInput): ScenarioUpsertPayload {
 const execution = buildScenarioExecutionPayload(input)
 return {
  ...execution, name: input.name.trim(),
  ...(input.discardStoredRuntimeSettings && execution.runtime_settings === undefined ? {runtime_settings: {}} : {}),
  ...(input.projectId ? {project_id: input.projectId} : {}),
  ...(input.workloadShapeId !== undefined ? {workload_shape_id: input.workloadShapeId} : {}),
  ...(input.sourceScenarioId ? {source_scenario_id: input.sourceScenarioId} : {}),
 }
}

export function buildCreateTestPayload(input: CreateTestPayloadInput): CreateTestPayload {
 const execution = buildScenarioExecutionPayload(input)
 return {
  ...execution,
  // The create API uses absent goal_config to inherit a revision source. A
  // source-owned config that was explicitly emptied must instead replace it.
  ...(input.revisionSourceTestId && input.sourceGoalConfigPresent && execution.goal_config === undefined ? { goal_config: {} } : {}),
  ...(input.revisionSourceTestId && input.sourceRuntimeSettingsPresent && execution.runtime_settings === undefined ? { runtime_settings: {} } : {}),
  ...(input.revisionSourceTestId && input.sourceStartDelayPresent && execution.start_delay === undefined ? { start_delay: '0s' } : {}),
  ...(input.monitorBindings !== undefined ? {monitor_bindings: structuredClone(input.monitorBindings)} : {}),
  ...(input.analysisPolicySelections !== undefined ? {analysis_policy_selections: structuredClone(input.analysisPolicySelections)} : {}),
  ...(input.name ? {name: input.name} : {}),
  ...(input.projectId ? {project_id: input.projectId} : {}),
  ...(input.applicationId ? {application_id: input.applicationId} : {}),
  ...(input.releaseId ? {release_id: input.releaseId} : {}),
  ...(input.scenarioId ? {scenario_id: input.scenarioId} : {}),
  ...(input.revisionSourceTestId ? {revision_source_test_id: input.revisionSourceTestId} : {}),
  ...(input.folderId !== undefined ? {folder_id: input.folderId} : {}),
  ...(input.elkConnectionId ? {elk_capture: {connection_id: input.elkConnectionId}} : {}),
  ...(input.dynatraceConnectionId ? {dynatrace_capture: {connection_id: input.dynatraceConnectionId}} : {}),
 }
}
